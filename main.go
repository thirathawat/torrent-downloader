// Command torrent-downloader downloads the files of a torrent.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unicode/utf8"

	"github.com/thirathawat/torrent-downloader/internal/download"
	"github.com/thirathawat/torrent-downloader/internal/metainfo"
	"github.com/thirathawat/torrent-downloader/internal/peer"
	"github.com/thirathawat/torrent-downloader/internal/storage"
)

const usage = `Usage: torrent-downloader [OPTIONS] FILE|MAGNET

Download the files of a torrent. FILE is a torrent file, and MAGNET is a magnet
link. To continue a download, run the same command again.

Options:
`

type config struct {
	dir    string
	list   bool
	source string
}

func main() {
	cfg, err := parseConfig(os.Args[1:], os.Stdout)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		printError(err)
		fmt.Fprintln(os.Stderr, "For help, run torrent-downloader -h.")
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	context.AfterFunc(ctx, stop) // A second Control+C ends the program at once.
	err = run(ctx, cfg, os.Stdout, terminalOrDiscard(os.Stderr))
	if ctx.Err() != nil && errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "torrent-downloader: interrupted. To continue, run the same command again.")
		os.Exit(130)
	}
	if err != nil {
		printError(err)
		os.Exit(1)
	}
}

// printError escapes err, because it can contain text from the network.
func printError(err error) {
	fmt.Fprintln(os.Stderr, "torrent-downloader:", escapeControlCharacters(err.Error()))
}

// parseConfig reads command-line arguments. If they ask for help, it writes the usage
// to output.
func parseConfig(args []string, output io.Writer) (config, error) {
	var cfg config
	flags := flag.NewFlagSet("torrent-downloader", flag.ContinueOnError)
	// The caller reports errors, so only a request for help prints here.
	flags.SetOutput(io.Discard)
	flags.StringVar(&cfg.dir, "dir", ".", "save the files in this `directory`")
	flags.BoolVar(&cfg.list, "list", false, "print the size in bytes and the path of each file, without downloading")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			if _, err := io.WriteString(output, usage); err != nil {
				return config{}, err
			}
			flags.SetOutput(output)
			flags.PrintDefaults()
		}
		return config{}, err
	}
	if flags.NArg() != 1 {
		return config{}, fmt.Errorf("expected 1 torrent after the options, but got %d arguments", flags.NArg())
	}
	cfg.source = flags.Arg(0)
	return cfg, nil
}

// run lists or downloads the files of the torrent. It shows the progress in terminal.
func run(ctx context.Context, cfg config, stdout, terminal io.Writer) error {
	torrent, err := loadTorrent(ctx, cfg.source, terminal)
	if err != nil {
		return err
	}
	if cfg.list {
		return listFiles(stdout, torrent.Info)
	}

	saved := printable(filepath.Join(cfg.dir, torrent.Info.Name))
	isComplete, err := storage.IsComplete(ctx, cfg.dir, torrent.Info)
	if err != nil {
		return err
	}
	if isComplete {
		_, err := fmt.Fprintln(stdout, saved, "is already complete")
		return err
	}
	if err := save(ctx, cfg.dir, torrent, terminal); err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, "Saved", saved)
	return err
}

// save downloads what's missing of the torrent to dir.
func save(ctx context.Context, dir string, torrent metainfo.Torrent, terminal io.Writer) (err error) {
	partial, err := storage.OpenPartial(dir, torrent.Info)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, partial.Close()) }()
	found, err := partial.FindPieces(ctx)
	if err != nil {
		return err
	}
	if err := downloadPieces(ctx, download.New(torrent, peer.NewID(), partial, found), terminal); err != nil {
		return err
	}
	return partial.Finish()
}

// downloadPieces runs current and shows its progress meanwhile.
func downloadPieces(ctx context.Context, current *download.Download, terminal io.Writer) error {
	progressContext, stop := context.WithCancel(ctx)
	var display sync.WaitGroup
	defer display.Wait()
	defer stop()
	display.Go(func() { showProgress(progressContext, terminal, current.Progress) })
	return current.Run(ctx)
}

// loadTorrent reads a torrent file, or gets the description of a magnet link from peers.
func loadTorrent(ctx context.Context, source string, terminal io.Writer) (metainfo.Torrent, error) {
	if !metainfo.IsMagnet(source) {
		return readTorrent(source)
	}
	magnet, err := metainfo.ParseMagnet(source)
	if err != nil {
		return metainfo.Torrent{}, err
	}
	showStatus(terminal, "Getting the list of files from peers")
	defer showStatus(terminal, "")
	info, err := download.FetchInfo(ctx, magnet, peer.NewID())
	if err != nil {
		return metainfo.Torrent{}, err
	}
	return metainfo.Torrent{Info: info, Trackers: magnet.Trackers}, nil
}

func readTorrent(file string) (metainfo.Torrent, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return metainfo.Torrent{}, err
	}
	torrent, err := metainfo.ParseTorrent(data)
	if err != nil {
		return metainfo.Torrent{}, fmt.Errorf("read torrent %s: %w", file, err)
	}
	return torrent, nil
}

func listFiles(stdout io.Writer, info metainfo.Info) error {
	for _, file := range info.Files {
		if file.Padding {
			continue
		}
		name := printable(path.Join(info.Name, file.Path))
		if _, err := fmt.Fprintf(stdout, "%d\t%s\n", file.Length, name); err != nil {
			return err
		}
	}
	return nil
}

// printable returns name, or a quoted form if name has a double quote, a backslash, or a
// character that isn't printable. Such a character could control the terminal.
func printable(name string) string {
	quoted := strconv.Quote(name)
	if quoted == `"`+name+`"` {
		return name
	}
	return quoted
}

// escapeControlCharacters escapes the characters of text that aren't printable, except
// for the ends of lines.
func escapeControlCharacters(text string) string {
	var escaped strings.Builder
	for len(text) > 0 {
		char, size := utf8.DecodeRuneInString(text)
		isInvalid := char == utf8.RuneError && size == 1
		if char == '\n' || strconv.IsPrint(char) && !isInvalid {
			escaped.WriteString(text[:size])
		} else {
			quoted := strconv.Quote(text[:size])
			escaped.WriteString(quoted[1 : len(quoted)-1])
		}
		text = text[size:]
	}
	return escaped.String()
}
