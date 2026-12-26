package main

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thirathawat/torrent-downloader/internal/storage"
	"github.com/thirathawat/torrent-downloader/internal/swarmtest"
)

// writeSwarmTorrent returns the path of a torrent file for torrent, with tracker.
func writeSwarmTorrent(t *testing.T, torrent swarmtest.Torrent, tracker *swarmtest.Tracker) string {
	t.Helper()
	file := "d8:announce" + encodeText(t, tracker.URL) + "4:info" + string(torrent.EncodedInfo) + "e"
	path := filepath.Join(t.TempDir(), "test.torrent")
	if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	return path
}

func TestRunDownloadsATorrent(t *testing.T) {
	torrent := swarmtest.NewTorrent(t, strings.Repeat("0123456789", 10_000), 1<<15)
	tracker := swarmtest.StartTracker(t, swarmtest.Peer{Torrent: torrent}.Start(t))
	cfg := config{dir: filepath.Join(t.TempDir(), "downloads"), source: writeSwarmTorrent(t, torrent, tracker)}
	saved := filepath.Join(cfg.dir, "test.bin")

	var stdout bytes.Buffer
	if err := run(t.Context(), cfg, &stdout, &bytes.Buffer{}); err != nil {
		t.Fatalf("run() error = %v", err)
	}
	if content, err := os.ReadFile(saved); err != nil || string(content) != torrent.Content {
		t.Errorf("ReadFile() = %d bytes, %v, want the content of the torrent", len(content), err)
	}
	if want := "Saved " + saved + "\n"; stdout.String() != want {
		t.Errorf("run() printed %q, want %q", stdout.String(), want)
	}

	requests := len(tracker.Events())
	stdout.Reset()
	if err := run(t.Context(), cfg, &stdout, &bytes.Buffer{}); err != nil {
		t.Fatalf("run() again: error = %v", err)
	}
	if want := saved + " is already complete\n"; stdout.String() != want {
		t.Errorf("run() again printed %q, want %q", stdout.String(), want)
	}
	if after := len(tracker.Events()); after != requests {
		t.Errorf("run() again sent %d requests to the tracker, want none", after-requests)
	}
}

func TestRunWithAMagnetLink(t *testing.T) {
	torrent := swarmtest.NewTorrent(t, strings.Repeat("0123456789", 10_000), 1<<15)
	tracker := swarmtest.StartTracker(t, swarmtest.Peer{Torrent: torrent}.Start(t))
	cfg := config{
		dir:    t.TempDir(),
		source: "magnet:?xt=urn:btih:" + torrent.Info.Hash.String() + "&tr=" + url.QueryEscape(tracker.URL),
		list:   true,
	}
	var stdout bytes.Buffer
	if err := run(t.Context(), cfg, &stdout, &bytes.Buffer{}); err != nil {
		t.Fatalf("run() with -list: error = %v", err)
	}
	if want := "100000\ttest.bin\n"; stdout.String() != want {
		t.Errorf("run() with -list printed %q, want %q", stdout.String(), want)
	}

	cfg.list = false
	if err := run(t.Context(), cfg, &stdout, &bytes.Buffer{}); err != nil {
		t.Fatalf("run() error = %v", err)
	}
	if content, err := os.ReadFile(filepath.Join(cfg.dir, "test.bin")); err != nil || string(content) != torrent.Content {
		t.Errorf("ReadFile() = %d bytes, %v, want the content of the torrent", len(content), err)
	}
}

func TestRunContinuesAfterInterrupt(t *testing.T) {
	torrent := swarmtest.NewTorrent(t, strings.Repeat("0123456789", 10_000), 1<<15)
	ctx, interrupt := context.WithCancel(t.Context())
	defer interrupt()
	first := swarmtest.Peer{
		Torrent: torrent,
		Pieces:  []int{0, 1},
		Reply: func(peer swarmtest.Peer, index, begin, length int) ([]byte, error) {
			if index == 1 {
				interrupt()
				return nil, nil
			}
			return peer.Block(index, begin, length), nil
		},
	}
	dir := t.TempDir()
	cfg := config{dir: dir, source: writeSwarmTorrent(t, torrent, swarmtest.StartTracker(t, first.Start(t)))}
	if err := run(ctx, cfg, &bytes.Buffer{}, &bytes.Buffer{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("run() error = %v, want %v", err, context.Canceled)
	}
	if _, err := os.Stat(filepath.Join(dir, "test.bin.part")); err != nil {
		t.Errorf("Stat(test.bin.part) error = %v", err)
	}

	second := swarmtest.Peer{Torrent: torrent}
	cfg.source = writeSwarmTorrent(t, torrent, swarmtest.StartTracker(t, second.Start(t)))
	if err := run(t.Context(), cfg, &bytes.Buffer{}, &bytes.Buffer{}); err != nil {
		t.Fatalf("run() again: error = %v", err)
	}
	if content, err := os.ReadFile(filepath.Join(dir, "test.bin")); err != nil || string(content) != torrent.Content {
		t.Errorf("ReadFile() = %d bytes, %v, want the content of the torrent", len(content), err)
	}
}

func TestRunDownloadsOnlyMissingPieces(t *testing.T) {
	const pieceLength = 1 << 15
	torrent := swarmtest.NewTorrent(t, strings.Repeat("0123456789", 10_000), pieceLength)
	seeder := swarmtest.Peer{
		Torrent: torrent,
		Reply: func(peer swarmtest.Peer, index, begin, length int) ([]byte, error) {
			if index < 2 {
				t.Errorf("run() requested piece %d, which was already there", index)
			}
			return peer.Block(index, begin, length), nil
		},
	}
	cfg := config{dir: t.TempDir(), source: writeSwarmTorrent(t, torrent, swarmtest.StartTracker(t, seeder.Start(t)))}
	path := filepath.Join(cfg.dir, "test.bin")
	if err := os.WriteFile(path+".part", []byte(torrent.Content[:2*pieceLength]), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	if err := run(t.Context(), cfg, &bytes.Buffer{}, &bytes.Buffer{}); err != nil {
		t.Fatalf("run() error = %v", err)
	}
	if content, err := os.ReadFile(path); err != nil || string(content) != torrent.Content {
		t.Errorf("ReadFile() = %d bytes, %v, want the content of the torrent", len(content), err)
	}
}

func TestRunKeepsOtherFiles(t *testing.T) {
	torrent := swarmtest.NewTorrent(t, "content of the torrent", 100)
	dir := t.TempDir()
	path := filepath.Join(dir, "test.bin")
	if err := os.WriteFile(path, []byte("mine"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	cfg := config{dir: dir, source: writeSwarmTorrent(t, torrent, swarmtest.StartTracker(t))}
	if err := run(t.Context(), cfg, &bytes.Buffer{}, &bytes.Buffer{}); !errors.Is(err, storage.ErrExists) {
		t.Errorf("run() error = %v, want %v", err, storage.ErrExists)
	}
	if content, err := os.ReadFile(path); err != nil || string(content) != "mine" {
		t.Errorf("ReadFile() = %q, %v, want mine", content, err)
	}
	if _, err := os.Stat(path + ".part"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Stat(test.bin.part) error = %v, want %v", err, os.ErrNotExist)
	}
}
