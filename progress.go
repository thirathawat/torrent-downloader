package main

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"time"

	"github.com/thirathawat/torrent-downloader/internal/download"
)

const (
	progressInterval = time.Second
	// clearLine moves the cursor to the start of the line and deletes the line.
	clearLine = "\r\x1b[K"
)

// showProgress writes a status line to terminal until ctx is canceled.
func showProgress(ctx context.Context, terminal io.Writer, current func() download.Progress) {
	ticker := time.NewTicker(progressInterval)
	defer ticker.Stop()
	var meter speedometer
	for {
		progress := current()
		meter.add(time.Now(), progress.Done)
		showStatus(terminal, formatProgress(progress, meter.speed()))
		select {
		case <-ticker.C:
		case <-ctx.Done():
			showStatus(terminal, "")
			return
		}
	}
}

// showStatus replaces the status line with text.
func showStatus(terminal io.Writer, text string) {
	// The download doesn't depend on the terminal.
	_, _ = io.WriteString(terminal, clearLine+text) //nolint:errcheck // See above.
}

func formatProgress(progress download.Progress, bytesPerSecond float64) string {
	percent := 100.0
	if progress.Done < progress.Total {
		// Rounding down keeps 100% for a complete download.
		percent = math.Floor(1000*float64(progress.Done)/float64(progress.Total)) / 10
	}
	peers := "peers"
	if progress.Peers == 1 {
		peers = "peer"
	}
	return fmt.Sprintf("%.1f%% of %s, %s/s, %d %s",
		percent, formatSize(float64(progress.Total)), formatSize(bytesPerSecond), progress.Peers, peers)
}

func formatSize(bytes float64) string {
	if bytes < 1024 {
		return fmt.Sprintf("%.0f B", bytes)
	}
	units := []string{"KiB", "MiB", "GiB", "TiB"}
	size := bytes / 1024
	unit := 0
	for size >= 1024 && unit < len(units)-1 {
		size /= 1024
		unit++
	}
	return fmt.Sprintf("%.1f %s", size, units[unit])
}

// speedometer measures the speed over the last seconds.
type speedometer struct {
	samples []sample
}

type sample struct {
	at   time.Time
	done int64
}

func (s *speedometer) add(at time.Time, done int64) {
	const maxSamples = 10
	s.samples = append(s.samples, sample{at: at, done: done})
	if len(s.samples) > maxSamples {
		s.samples = s.samples[1:]
	}
}

// speed returns the number of bytes per second.
func (s *speedometer) speed() float64 {
	first, last := s.samples[0], s.samples[len(s.samples)-1]
	seconds := last.at.Sub(first.at).Seconds()
	if seconds == 0 {
		return 0
	}
	return float64(last.done-first.done) / seconds
}

// terminalOrDiscard returns file if it's a terminal. Otherwise, it returns a writer
// that ignores everything, because a status line isn't useful in a file.
func terminalOrDiscard(file *os.File) io.Writer {
	status, err := file.Stat()
	if err != nil || status.Mode()&os.ModeCharDevice == 0 {
		return io.Discard
	}
	return file
}
