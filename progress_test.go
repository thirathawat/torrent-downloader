package main

import (
	"testing"
	"time"

	"github.com/thirathawat/torrent-downloader/internal/download"
)

func TestFormatProgress(t *testing.T) {
	tests := map[string]struct {
		progress download.Progress
		speed    float64
		want     string
	}{
		"in the middle": {
			download.Progress{Done: 512 << 20, Total: 2 << 30, Peers: 3}, 10.5 * (1 << 20),
			"25.0% of 2.0 GiB, 10.5 MiB/s, 3 peers",
		},
		"empty torrent":   {download.Progress{}, 0, "100.0% of 0 B, 0 B/s, 0 peers"},
		"one peer":        {download.Progress{Done: 999, Total: 1000, Peers: 1}, 100, "99.9% of 1000 B, 100 B/s, 1 peer"},
		"nearly complete": {download.Progress{Done: 99_999, Total: 100_000}, 0, "99.9% of 97.7 KiB, 0 B/s, 0 peers"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if text := formatProgress(test.progress, test.speed); text != test.want {
				t.Errorf("formatProgress() = %q, want %q", text, test.want)
			}
		})
	}
}

func TestSpeedometer(t *testing.T) {
	var meter speedometer
	start := time.Now()
	meter.add(start, 1000)
	if speed := meter.speed(); speed != 0 {
		t.Errorf("speed() = %f with one value, want 0", speed)
	}
	meter.add(start.Add(2*time.Second), 5000)
	if speed := meter.speed(); speed != 2000 {
		t.Errorf("speed() = %f, want 2000", speed)
	}
	// Only the last values count, so the speed follows changes.
	for second := range 20 {
		meter.add(start.Add(time.Duration(3+second)*time.Second), 5000)
	}
	if speed := meter.speed(); speed != 0 {
		t.Errorf("speed() = %f after a long pause, want 0", speed)
	}
}
