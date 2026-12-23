package download

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/thirathawat/torrent-downloader/internal/peer"
	"github.com/thirathawat/torrent-downloader/internal/swarmtest"
)

func TestSwarmLimitsVisits(t *testing.T) {
	addresses := make([]netip.AddrPort, maxNewPeers+50)
	for i := range addresses {
		addresses[i] = netip.AddrPortFrom(netip.AddrFrom4([4]byte{10, 0, 0, 1}), uint16(1000+i))
	}
	addresses[1] = addresses[0]
	tracker := swarmtest.StartTracker(t, addresses...)

	var mu sync.Mutex
	visits := map[netip.AddrPort]int{}
	total := func() int {
		mu.Lock()
		defer mu.Unlock()
		sum := 0
		for _, count := range visits {
			sum += count
		}
		return sum
	}
	release := make(chan struct{})
	peers := swarm{
		peerID:     peer.NewID(),
		trackers:   []string{tracker.URL},
		retryDelay: time.Hour,
		progress:   func() (downloaded, left int64) { return 0, 1 },
		visit: func(ctx context.Context, address netip.AddrPort) error {
			mu.Lock()
			visits[address]++
			mu.Unlock()
			select {
			case <-release:
			case <-ctx.Done():
			}
			return errUnwanted
		},
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error)
	go func() { done <- peers.run(ctx) }()

	// waitFor also gives the swarm time for visits beyond want.
	waitFor := func(want int) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); total() < want && time.Now().Before(deadline); {
			time.Sleep(time.Millisecond)
		}
		time.Sleep(20 * time.Millisecond)
		if visited := total(); visited != want {
			t.Errorf("the swarm made %d visits, want %d", visited, want)
		}
	}
	waitFor(maxPeers)
	close(release)
	waitFor(maxNewPeers)
	if count := visits[addresses[0]]; count != 1 {
		t.Errorf("the swarm visited the repeated address %d times, want 1", count)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("run() error = %v, want %v", err, context.Canceled)
	}
}
