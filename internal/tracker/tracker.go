// Package tracker asks trackers for the addresses of peers.
package tracker

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"time"

	"github.com/thirathawat/torrent-downloader/internal/metainfo"
)

// port is what trackers tell other peers. The program accepts no connections, but
// trackers can refuse a request without a port.
const port = 6881

// A tracker can't make a client announce all the time, or stop it from announcing.
const (
	minInterval = time.Minute
	maxInterval = time.Hour
)

// Event tells a tracker why it gets a request.
type Event int

const (
	// Regular is a request after the interval of the last reply.
	Regular Event = iota
	// Started is the first request.
	Started
	// Stopped means that the client no longer needs peers.
	Stopped
)

// Request describes the client and its progress.
type Request struct {
	InfoHash metainfo.Hash
	PeerID   [20]byte
	// Downloaded and Left are in bytes.
	Downloaded int64
	Left       int64
	Event      Event
}

// Reply is the reply of a tracker.
type Reply struct {
	Peers []netip.AddrPort
	// Interval is how long to wait before the next request.
	Interval time.Duration
}

// Announce sends request to the tracker at trackerURL, which must be an HTTP, HTTPS, or
// UDP URL. Without a reply, it returns an error at most about 90 seconds after it has
// found the address of the host.
//
// The text of an error can contain control characters from the tracker.
func Announce(ctx context.Context, trackerURL string, request Request) (Reply, error) {
	parsed, err := url.Parse(trackerURL)
	if err != nil || parsed.Host == "" {
		// The URL can contain a passkey, so errors have only the host.
		return Reply{}, errors.New("invalid tracker URL")
	}

	var reply Reply
	switch parsed.Scheme {
	case "http", "https":
		reply, err = announceHTTP(ctx, parsed, request)
	case "udp":
		reply, err = announceUDP(ctx, parsed.Host, request, udpTimeouts)
	default:
		return Reply{}, fmt.Errorf("tracker %s: scheme %q isn't supported", parsed.Host, parsed.Scheme)
	}
	if err != nil {
		return Reply{}, fmt.Errorf("tracker %s: %w", parsed.Host, err)
	}
	return reply, nil
}

func newReply(peers []netip.AddrPort, intervalSeconds int64) Reply {
	seconds := min(max(intervalSeconds, int64(minInterval/time.Second)), int64(maxInterval/time.Second))
	return Reply{
		Peers:    slices.DeleteFunc(peers, unusable),
		Interval: time.Duration(seconds) * time.Second,
	}
}

func unusable(peer netip.AddrPort) bool {
	address := peer.Addr()
	return peer.Port() == 0 || address.IsUnspecified() || address.IsMulticast() || address.Zone() != ""
}

// parseCompactPeers reads peers that each have addressSize bytes for the IP address and
// 2 bytes for the port.
func parseCompactPeers(data []byte, addressSize int) ([]netip.AddrPort, error) {
	peerSize := addressSize + 2
	if len(data)%peerSize != 0 {
		return nil, errors.New("list ends with a part of a peer")
	}
	var peers []netip.AddrPort
	for peer := range slices.Chunk(data, peerSize) {
		address, ok := netip.AddrFromSlice(peer[:addressSize])
		if !ok {
			return nil, fmt.Errorf("IP addresses don't have %d bytes", addressSize)
		}
		peers = append(peers, netip.AddrPortFrom(address.Unmap(), binary.BigEndian.Uint16(peer[addressSize:])))
	}
	return peers, nil
}
