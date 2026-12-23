package tracker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/thirathawat/torrent-downloader/internal/bencode"
)

const (
	httpTimeout      = 30 * time.Second
	maxHTTPReplySize = 1 << 20
)

func announceHTTP(ctx context.Context, trackerURL *url.URL, request Request) (Reply, error) {
	ctx, cancel := context.WithTimeout(ctx, httpTimeout)
	defer cancel()
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodGet, announceURL(trackerURL, request), nil)
	if err != nil {
		return Reply{}, err
	}
	response, err := http.DefaultClient.Do(httpRequest)
	if err != nil {
		// The text of a url.Error contains the whole URL.
		if urlError, ok := errors.AsType[*url.Error](err); ok {
			err = urlError.Err
		}
		return Reply{}, err
	}
	defer response.Body.Close() //nolint:errcheck // The body is only read, so nothing can be lost.
	if response.StatusCode != http.StatusOK {
		return Reply{}, fmt.Errorf("HTTP status %q", response.Status)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxHTTPReplySize))
	if err != nil {
		return Reply{}, err
	}
	return parseHTTPReply(body)
}

// announceURL adds request to the query of trackerURL, and keeps what's already there.
func announceURL(trackerURL *url.URL, request Request) string {
	query := url.Values{
		"info_hash":  {string(request.InfoHash[:])},
		"peer_id":    {string(request.PeerID[:])},
		"port":       {strconv.Itoa(port)},
		"uploaded":   {"0"},
		"downloaded": {strconv.FormatInt(request.Downloaded, 10)},
		"left":       {strconv.FormatInt(request.Left, 10)},
		"compact":    {"1"},
	}
	switch request.Event {
	case Started:
		query.Set("event", "started")
	case Stopped:
		query.Set("event", "stopped")
	}
	// Some trackers don't read "+" as a space.
	encoded := strings.ReplaceAll(query.Encode(), "+", "%20")

	announce := *trackerURL
	if announce.RawQuery != "" {
		encoded = announce.RawQuery + "&" + encoded
	}
	announce.RawQuery = encoded
	return announce.String()
}

func parseHTTPReply(body []byte) (Reply, error) {
	value, _, err := bencode.ParsePrefix(body) // Some trackers add a new line.
	if err != nil {
		return Reply{}, fmt.Errorf("invalid reply: %w", err)
	}
	dict, err := value.Dict()
	if err != nil {
		return Reply{}, fmt.Errorf("invalid reply: %w", err)
	}
	if reason, err := dict.Text("failure reason"); err == nil {
		return Reply{}, fmt.Errorf("refused: %q", reason)
	}

	peers, err := parsePeers(dict)
	if err != nil {
		return Reply{}, fmt.Errorf("invalid reply: %w", err)
	}
	var interval int64
	if _, ok := dict["interval"]; ok {
		if interval, err = dict.Int("interval"); err != nil {
			return Reply{}, fmt.Errorf("invalid reply: %w", err)
		}
	}
	return newReply(peers, interval), nil
}

func parsePeers(dict bencode.Dict) ([]netip.AddrPort, error) {
	var peers []netip.AddrPort
	if value, ok := dict["peers"]; ok {
		var err error
		if peers, err = parsePeerList(value); err != nil {
			return nil, err
		}
	}
	if _, ok := dict["peers6"]; ok {
		compact, err := dict.Text("peers6")
		if err != nil {
			return nil, err
		}
		ipv6Peers, err := parseCompactPeers([]byte(compact), net.IPv6len)
		if err != nil {
			return nil, err
		}
		peers = append(peers, ipv6Peers...)
	}
	return peers, nil
}

// parsePeerList reads the "peers" of a reply. They're either compact with IPv4 addresses,
// or a list of dictionaries that can also contain IPv6 addresses.
func parsePeerList(value bencode.Value) ([]netip.AddrPort, error) {
	if compact, err := value.Text(); err == nil {
		return parseCompactPeers([]byte(compact), net.IPv4len)
	}
	entries, err := value.List()
	if err != nil {
		return nil, errors.New("peers are neither a text nor a list")
	}
	var peers []netip.AddrPort
	for _, entry := range entries {
		dict, err := entry.Dict()
		if err != nil {
			return nil, err
		}
		ip, err := dict.Text("ip")
		if err != nil {
			return nil, err
		}
		peerPort, err := dict.Int("port")
		if err != nil {
			return nil, err
		}
		address, err := netip.ParseAddr(ip)
		if err != nil || peerPort < 0 || peerPort > math.MaxUint16 {
			continue // The IP address can be a domain name, which peers rarely have.
		}
		peers = append(peers, netip.AddrPortFrom(address.Unmap(), uint16(peerPort)))
	}
	return peers, nil
}
