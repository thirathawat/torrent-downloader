package download

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/thirathawat/torrent-downloader/internal/metainfo"
	"github.com/thirathawat/torrent-downloader/internal/peer"
	"github.com/thirathawat/torrent-downloader/internal/swarmtest"
)

func fetchInfo(t *testing.T, torrent swarmtest.Torrent, trackers ...*swarmtest.Tracker) (metainfo.Info, error) {
	t.Helper()
	magnet := metainfo.Magnet{InfoHash: torrent.Info.Hash}
	for _, tracker := range trackers {
		magnet.Trackers = append(magnet.Trackers, tracker.URL)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	return FetchInfo(ctx, magnet, peer.NewID())
}

func TestFetchInfo(t *testing.T) {
	torrent := newTorrent(t)
	other := newTorrent(t)
	other.EncodedInfo = []byte(strings.Replace(string(other.EncodedInfo), "test.bin", "evil.bin", 1))
	tracker := swarmtest.StartTracker(t,
		swarmtest.Peer{Torrent: other}.Start(t),
		swarmtest.Peer{Torrent: torrent}.Start(t),
	)
	info, err := fetchInfo(t, torrent, tracker)
	if err != nil {
		t.Fatalf("FetchInfo() error = %v", err)
	}
	if info.Name != "test.bin" || info.Hash != torrent.Info.Hash || info.PieceCount() != 5 {
		t.Errorf("FetchInfo() = %q with %d pieces, want test.bin with 5", info.Name, info.PieceCount())
	}
	if events := tracker.Events(); !slices.Equal(events, []string{"started", "stopped"}) {
		t.Errorf("the tracker got the events %q, want started and stopped", events)
	}
	// Trackers don't name peers to a client that needs nothing.
	if left := tracker.Requests()[0].Get("left"); left == "0" {
		t.Error("the tracker got left = 0, want more")
	}
}

func TestFetchInfoFromAPeerWithWrongContent(t *testing.T) {
	torrent := newTorrent(t)
	address := swarmtest.Peer{Torrent: torrent}.Start(t)
	torrent.EncodedInfo[0]++ // The peer shares the same bytes.
	if _, err := fetchInfoFrom(t.Context(), address, torrent.Info.Hash, peer.NewID()); !errors.Is(err, errUnwanted) {
		t.Errorf("fetchInfoFrom() error = %v, want %v", err, errUnwanted)
	}
}

func TestFetchInfoReportsUnsupportedTorrents(t *testing.T) {
	// The hash is right, so other peers can't have anything else.
	torrent := swarmtest.NewTorrentWithInfo(t, map[string]any{"name": "..", "length": 0, "piece length": 1, "pieces": ""})
	tracker := swarmtest.StartTracker(t, swarmtest.Peer{Torrent: torrent}.Start(t))
	if _, err := fetchInfo(t, torrent, tracker); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("FetchInfo() error = %v, want one about the name", err)
	}
}

func TestFetchInfoNeedsATracker(t *testing.T) {
	if _, err := fetchInfo(t, newTorrent(t)); err == nil {
		t.Error("FetchInfo() error = nil, want an error")
	}
}
