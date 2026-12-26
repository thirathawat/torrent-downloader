package download

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thirathawat/torrent-downloader/internal/metainfo"
	"github.com/thirathawat/torrent-downloader/internal/peer"
	"github.com/thirathawat/torrent-downloader/internal/storage"
	"github.com/thirathawat/torrent-downloader/internal/swarmtest"
)

const pieceLength = 20_000 // More than one block.

func newTorrent(t *testing.T) swarmtest.Torrent {
	t.Helper()
	var content strings.Builder
	for i := range 90_001 {
		content.WriteByte(byte(i / 251))
	}
	return swarmtest.NewTorrent(t, content.String(), pieceLength)
}

// newDownload returns a download into a temporary directory from the peers of trackers.
func newDownload(t *testing.T, torrent swarmtest.Torrent, trackers ...*swarmtest.Tracker) (*Download, string) {
	t.Helper()
	dir := t.TempDir()
	partial, err := storage.OpenPartial(dir, torrent.Info)
	if err != nil {
		t.Fatalf("OpenPartial() error = %v", err)
	}
	t.Cleanup(func() {
		if err := partial.Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})
	var urls []string
	for _, tracker := range trackers {
		urls = append(urls, tracker.URL)
	}
	download := New(metainfo.Torrent{Info: torrent.Info, Trackers: urls}, peer.NewID(), partial, make([]bool, torrent.Info.PieceCount()))
	download.retryDelay = time.Millisecond
	return download, filepath.Join(dir, "test.bin.part")
}

func run(t *testing.T, download *Download) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	return download.Run(ctx)
}

func checkContent(t *testing.T, path, want string) {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if string(content) != want {
		t.Error("the file has other content than the torrent")
	}
}

func TestRunDownloadsFromSeveralPeers(t *testing.T) {
	torrent := newTorrent(t)
	first := swarmtest.Peer{Torrent: torrent, Pieces: []int{0, 1, 4}}.Start(t)
	second := swarmtest.Peer{Torrent: torrent, Pieces: []int{2, 3}}.Start(t)
	tracker, other := swarmtest.StartTracker(t, first), swarmtest.StartTracker(t, first, second)
	download, path := newDownload(t, torrent, tracker, other)

	if err := run(t, download); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	checkContent(t, path, torrent.Content)
	want := Progress{Done: torrent.Info.Length, Total: torrent.Info.Length}
	if progress := download.Progress(); progress != want {
		t.Errorf("Progress() = %+v, want %+v", progress, want)
	}
	for _, tracker := range []*swarmtest.Tracker{tracker, other} {
		if events := tracker.Events(); !slices.Equal(events, []string{"started", "stopped"}) {
			t.Errorf("the tracker got the events %q, want started and stopped", events)
		}
	}
}

func TestRunDownloadsOnlyMissingPieces(t *testing.T) {
	torrent := newTorrent(t)
	tracker := swarmtest.StartTracker(t, swarmtest.Peer{Torrent: torrent, Pieces: []int{1, 3}}.Start(t))
	download, _ := newDownload(t, torrent, tracker)
	download = New(download.torrent, peer.NewID(), download.partial, []bool{true, false, true, false, true})
	if done := download.Progress().Done; done != 50_001 {
		t.Errorf("Progress().Done = %d before Run(), want 50001", done)
	}
	if err := run(t, download); err != nil {
		t.Errorf("Run() error = %v", err)
	}

	// Trackers count only what this run downloads.
	requests := tracker.Requests()
	want := []struct{ downloaded, left string }{{"0", "40000"}, {"40000", "0"}}
	if len(requests) != len(want) {
		t.Fatalf("the tracker got %d requests, want %d", len(requests), len(want))
	}
	for i, request := range requests {
		if downloaded, left := request.Get("downloaded"), request.Get("left"); downloaded != want[i].downloaded || left != want[i].left {
			t.Errorf("request %d has downloaded = %s and left = %s, want %+v", i, downloaded, left, want[i])
		}
	}
}

func TestRunWithoutMissingPieces(t *testing.T) {
	torrent := newTorrent(t)
	download, _ := newDownload(t, torrent)
	download = New(download.torrent, peer.NewID(), download.partial, []bool{true, true, true, true, true})
	if err := run(t, download); err != nil {
		t.Errorf("Run() error = %v", err)
	}
}

func TestRunDropsPeersWithWrongContent(t *testing.T) {
	torrent := newTorrent(t)
	var wrongBlocks atomic.Int32
	wrong := swarmtest.Peer{
		Torrent: torrent,
		Reply: func(peer swarmtest.Peer, index, begin, length int) ([]byte, error) {
			wrongBlocks.Add(1)
			block := peer.Block(index, begin, length)
			block[len(block)-1]++
			return block, nil
		},
	}
	// Only the other peer can complete the download, after the first had its chance.
	right := swarmtest.Peer{
		Torrent: torrent,
		Reply: func(peer swarmtest.Peer, index, begin, length int) ([]byte, error) {
			for wrongBlocks.Load() == 0 {
				time.Sleep(time.Millisecond)
			}
			return peer.Block(index, begin, length), nil
		},
	}
	download, path := newDownload(t, torrent, swarmtest.StartTracker(t, wrong.Start(t), right.Start(t)))
	if err := run(t, download); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	checkContent(t, path, torrent.Content)
	if blocks := wrongBlocks.Load(); blocks > 2 {
		t.Errorf("the peer with wrong content got %d requests, want those for 1 piece", blocks)
	}
}

func TestRunConnectsAgain(t *testing.T) {
	torrent := newTorrent(t)
	var requests atomic.Int32
	address := swarmtest.Peer{
		Torrent: torrent,
		Reply: func(peer swarmtest.Peer, index, begin, length int) ([]byte, error) {
			if requests.Add(1)%4 == 0 {
				return nil, io.EOF
			}
			return peer.Block(index, begin, length), nil
		},
	}.Start(t)
	download, path := newDownload(t, torrent, swarmtest.StartTracker(t, address))
	if err := run(t, download); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	checkContent(t, path, torrent.Content)
}

func TestRunReplacesStalledPeers(t *testing.T) {
	torrent := newTorrent(t)
	stalled := make(chan struct{}, 10)
	slow := swarmtest.Peer{
		Torrent: torrent,
		Reply: func(swarmtest.Peer, int, int, int) ([]byte, error) {
			stalled <- struct{}{}
			return nil, nil
		},
	}
	fast := swarmtest.Peer{
		Torrent: torrent,
		Reply: func(peer swarmtest.Peer, index, begin, length int) ([]byte, error) {
			if len(stalled) == 0 {
				stalled <- <-stalled
			}
			return peer.Block(index, begin, length), nil
		},
	}
	download, path := newDownload(t, torrent, swarmtest.StartTracker(t, slow.Start(t), fast.Start(t)))
	download.pieces.patience = time.Millisecond
	if err := run(t, download); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	checkContent(t, path, torrent.Content)
}

func TestRunNeedsATracker(t *testing.T) {
	torrent := newTorrent(t)
	refusal := map[string]any{"failure reason": "unknown torrent"}
	first, second := swarmtest.StartTrackerWithReply(t, refusal), swarmtest.StartTrackerWithReply(t, refusal)

	download, _ := newDownload(t, torrent)
	if err := run(t, download); err == nil {
		t.Error("Run() without trackers: error = nil, want an error")
	}
	download, _ = newDownload(t, torrent, first, second)
	if err := run(t, download); err == nil || !strings.Contains(err.Error(), "unknown torrent") {
		t.Errorf("Run() with trackers that refuse: error = %v, want one with their reason", err)
	}

	address := swarmtest.Peer{Torrent: torrent}.Start(t)
	download, _ = newDownload(t, torrent, first, swarmtest.StartTracker(t, address))
	if err := run(t, download); err != nil {
		t.Errorf("Run() with one good tracker: error = %v", err)
	}
}

func TestRunStopsWhenCanceled(t *testing.T) {
	torrent := newTorrent(t)
	ctx, cancel := context.WithCancel(t.Context())
	address := swarmtest.Peer{
		Torrent: torrent,
		Reply: func(swarmtest.Peer, int, int, int) ([]byte, error) {
			cancel()
			return nil, nil
		},
	}.Start(t)
	tracker := swarmtest.StartTracker(t, address)
	download, _ := newDownload(t, torrent, tracker)
	if err := download.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("Run() error = %v, want %v", err, context.Canceled)
	}
	if events := tracker.Events(); !slices.Equal(events, []string{"started", "stopped"}) {
		t.Errorf("the tracker got the events %q, want started and stopped", events)
	}
}

func TestRunReportsStorageErrors(t *testing.T) {
	torrent := newTorrent(t)
	download, path := newDownload(t, torrent, swarmtest.StartTracker(t, swarmtest.Peer{Torrent: torrent}.Start(t)))
	if err := os.Remove(path); err != nil {
		t.Fatalf("Remove() error = %v", err)
	}
	if err := run(t, download); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Run() error = %v, want %v", err, os.ErrNotExist)
	}
}
