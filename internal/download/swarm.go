package download

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"time"

	"github.com/thirathawat/torrent-downloader/internal/metainfo"
	"github.com/thirathawat/torrent-downloader/internal/peer"
	"github.com/thirathawat/torrent-downloader/internal/tracker"
)

const (
	// maxPeers is the number of connections at the same time.
	maxPeers = 50
	// maxNewPeers is the number of new peers from one reply of a tracker, so that a tracker
	// can't crowd out the peers of the others.
	maxNewPeers = 200
	// defaultRetryDelay is the time before a tracker or a peer is asked again after an
	// error.
	defaultRetryDelay = time.Minute
	// stopTimeout limits how long the end of the program waits for trackers.
	stopTimeout = 2 * time.Second
)

// errUnwanted means that a peer isn't worth another connection.
var errUnwanted = errors.New("peer sent wrong content")

// swarm visits the peers that trackers name.
type swarm struct {
	infoHash   metainfo.Hash
	peerID     peer.ID
	trackers   []string
	retryDelay time.Duration
	// progress returns the numbers of downloaded and missing bytes for trackers.
	progress func() (downloaded, left int64)
	// visit uses a peer until the peer fails or ctx is canceled. It's called for several
	// peers at the same time.
	visit func(ctx context.Context, address netip.AddrPort) error
}

type announcement struct {
	trackerURL string
	peers      []netip.AddrPort
	err        error
}

// run visits peers until ctx is canceled, and returns the cause. It returns earlier if no
// tracker accepts the first request.
func (s *swarm) run(ctx context.Context) error {
	if len(s.trackers) == 0 {
		return errors.New("the torrent has no tracker, and other ways to find peers aren't supported")
	}
	ctx, cancel := context.WithCancel(ctx)
	var background sync.WaitGroup
	defer background.Wait()
	defer cancel()

	announcements := make(chan announcement)
	for _, trackerURL := range s.trackers {
		background.Go(func() { s.announce(ctx, trackerURL, announcements) })
	}

	var (
		finished   = make(chan struct{})
		candidates = make(chan netip.AddrPort) // Peers to visit again.
		known      = map[netip.AddrPort]bool{}
		queue      []netip.AddrPort
		active     int
		failures   = map[string]error{} // By tracker, until one replies.
		hasReply   bool
	)
	for {
		for ; active < maxPeers && len(queue) > 0; active++ {
			address := queue[0]
			queue = queue[1:]
			background.Go(func() { s.visitOnce(ctx, address, finished, candidates) })
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-finished:
			active--
		case address := <-candidates:
			queue = append(queue, address)
		case announcement := <-announcements:
			if announcement.err != nil {
				failures[announcement.trackerURL] = announcement.err
				if !hasReply && len(failures) == len(s.trackers) {
					return fmt.Errorf("no tracker is available: %w", joinValues(failures, s.trackers))
				}
				continue
			}
			hasReply = true
			newPeers := 0
			for _, address := range announcement.peers {
				if !known[address] && newPeers < maxNewPeers {
					known[address] = true
					queue = append(queue, address)
					newPeers++
				}
			}
		}
	}
}

// joinValues joins the errors in the order of keys.
func joinValues(failures map[string]error, keys []string) error {
	errs := make([]error, len(keys))
	for i, key := range keys {
		errs[i] = failures[key]
	}
	return errors.Join(errs...)
}

// visitOnce visits a peer, and offers it as a candidate again after a delay.
func (s *swarm) visitOnce(ctx context.Context, address netip.AddrPort, finished chan<- struct{}, candidates chan<- netip.AddrPort) {
	err := s.visit(ctx, address)
	select {
	case finished <- struct{}{}:
	case <-ctx.Done():
		return
	}
	if errors.Is(err, errUnwanted) || !sleep(ctx, s.retryDelay) {
		return
	}
	select {
	case candidates <- address:
	case <-ctx.Done():
	}
}

// announce sends requests to a tracker until ctx is canceled.
func (s *swarm) announce(ctx context.Context, trackerURL string, announcements chan<- announcement) {
	event := tracker.Started
	for {
		reply, err := tracker.Announce(ctx, trackerURL, s.request(event))
		delay := s.retryDelay
		if err == nil {
			event = tracker.Regular
			delay = reply.Interval
		}
		select {
		case announcements <- announcement{trackerURL: trackerURL, peers: reply.Peers, err: err}:
		case <-ctx.Done():
		}
		if !sleep(ctx, delay) {
			break
		}
	}
	if event == tracker.Regular {
		s.announceStop(ctx, trackerURL)
	}
}

// announceStop tells a tracker that the client leaves, although ctx is canceled.
func (s *swarm) announceStop(ctx context.Context, trackerURL string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTimeout)
	defer cancel()
	// Without this request, the tracker forgets the client after some time.
	_, _ = tracker.Announce(ctx, trackerURL, s.request(tracker.Stopped)) //nolint:errcheck // See above.
}

func (s *swarm) request(event tracker.Event) tracker.Request {
	downloaded, left := s.progress()
	return tracker.Request{InfoHash: s.infoHash, PeerID: s.peerID, Downloaded: downloaded, Left: left, Event: event}
}

// sleep waits for delay, and reports whether ctx is still active.
func sleep(ctx context.Context, delay time.Duration) bool {
	select {
	case <-time.After(delay):
		return ctx.Err() == nil
	case <-ctx.Done():
		return false
	}
}
