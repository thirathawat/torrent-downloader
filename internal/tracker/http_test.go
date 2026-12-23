package tracker

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/thirathawat/torrent-downloader/internal/bencode"
)

// request has bytes that a query string must escape.
var request = Request{
	InfoHash:   [20]byte([]byte("\x00 +&%\xff/=?#abcdefghij")),
	PeerID:     [20]byte([]byte("-TD0001-abcdefghijkl")),
	Downloaded: 10,
	Left:       15,
	Event:      Started,
}

// startHTTPTracker returns the URL of a tracker that replies with body, and the queries of
// the requests that it gets.
func startHTTPTracker(t *testing.T, status int, body string) (string, <-chan url.Values) {
	t.Helper()
	queries := make(chan url.Values, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries <- r.URL.Query()
		w.WriteHeader(status)
		if _, err := w.Write([]byte(body)); err != nil {
			t.Errorf("Write() error = %v", err)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL, queries
}

func encode(t *testing.T, value any) string {
	t.Helper()
	encoded, err := bencode.Encode(value)
	if err != nil {
		t.Fatalf("Encode() error = %v", err)
	}
	return string(encoded)
}

func addresses(texts ...string) []netip.AddrPort {
	var result []netip.AddrPort
	for _, text := range texts {
		result = append(result, netip.MustParseAddrPort(text))
	}
	return result
}

func TestAnnounceSendsTheRequest(t *testing.T) {
	trackerURL, queries := startHTTPTracker(t, http.StatusOK, encode(t, map[string]any{"interval": 1800, "peers": ""}))
	if _, err := Announce(t.Context(), trackerURL+"/announce?passkey=a%2Bb", request); err != nil {
		t.Fatalf("Announce() error = %v", err)
	}

	want := url.Values{
		"passkey":    {"a+b"},
		"info_hash":  {string(request.InfoHash[:])},
		"peer_id":    {string(request.PeerID[:])},
		"port":       {"6881"},
		"uploaded":   {"0"},
		"downloaded": {"10"},
		"left":       {"15"},
		"compact":    {"1"},
		"event":      {"started"},
	}
	if query := <-queries; !reflect.DeepEqual(query, want) {
		t.Errorf("Announce() sent %q, want %q", query, want)
	}
}

func TestAnnounceSendsTheEvent(t *testing.T) {
	for event, want := range map[Event][]string{Regular: nil, Started: {"started"}, Stopped: {"stopped"}} {
		trackerURL, queries := startHTTPTracker(t, http.StatusOK, encode(t, map[string]any{"peers": ""}))
		if _, err := Announce(t.Context(), trackerURL, Request{Event: event}); err != nil {
			t.Fatalf("Announce() error = %v", err)
		}
		if sent := (<-queries)["event"]; !reflect.DeepEqual(sent, want) {
			t.Errorf("Announce() with event %d sent %q, want %q", event, sent, want)
		}
	}
}

func TestAnnounceReturnsPeers(t *testing.T) {
	const ipv4 = "\x7f\x00\x00\x01\x1a\xe1" + "\x0a\x00\x00\x02\x00\x50"
	const ipv6 = "\x20\x01\x0d\xb8\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x01\x1a\xe1"
	tests := map[string]struct {
		reply map[string]any
		want  []netip.AddrPort
	}{
		"compact": {map[string]any{"peers": ipv4}, addresses("127.0.0.1:6881", "10.0.0.2:80")},
		"IPv6":    {map[string]any{"peers": ipv4[:6], "peers6": ipv6}, addresses("127.0.0.1:6881", "[2001:db8::1]:6881")},
		"list": {
			map[string]any{"peers": []any{
				map[string]any{"ip": "10.0.0.2", "port": 80, "peer id": "x"},
				map[string]any{"ip": "2001:db8::1", "port": 6881},
				map[string]any{"ip": "a-name.test", "port": 6881},
				map[string]any{"ip": "10.0.0.3", "port": 65536},
				map[string]any{"ip": "10.0.0.3", "port": -1},
				map[string]any{"ip": "fe80::1%eth0", "port": 6881},
			}},
			addresses("10.0.0.2:80", "[2001:db8::1]:6881"),
		},
		"unusable addresses": {
			map[string]any{"peers": "\x0a\x00\x00\x02\x00\x00" + "\x00\x00\x00\x00\x1a\xe1" + ipv4[:6]},
			addresses("127.0.0.1:6881"),
		},
		"none": {map[string]any{}, nil},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			trackerURL, _ := startHTTPTracker(t, http.StatusOK, encode(t, test.reply))
			reply, err := Announce(t.Context(), trackerURL, request)
			if err != nil {
				t.Fatalf("Announce() error = %v", err)
			}
			if !reflect.DeepEqual(reply.Peers, test.want) {
				t.Errorf("Announce() peers = %v, want %v", reply.Peers, test.want)
			}
		})
	}
}

func TestAnnounceEscapesSpacesInTheQuery(t *testing.T) {
	queries := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries <- r.URL.RawQuery
		if _, err := io.WriteString(w, "de"); err != nil {
			t.Errorf("WriteString() error = %v", err)
		}
	}))
	defer server.Close()
	if _, err := Announce(t.Context(), server.URL, request); err != nil {
		t.Fatalf("Announce() error = %v", err)
	}
	if query, want := <-queries, "info_hash=%00%20%2B%26%25%FF"; !strings.Contains(query, want) {
		t.Errorf("Announce() sent the query %s, want one with %s", query, want)
	}
}

func TestAnnounceIgnoresBytesAfterTheReply(t *testing.T) {
	trackerURL, _ := startHTTPTracker(t, http.StatusOK, encode(t, map[string]any{"interval": 1800})+"\n")
	if _, err := Announce(t.Context(), trackerURL, request); err != nil {
		t.Errorf("Announce() error = %v", err)
	}
}

func TestAnnounceLimitsTheInterval(t *testing.T) {
	tests := map[string]struct {
		reply map[string]any
		want  time.Duration
	}{
		"usual":     {map[string]any{"interval": 1800}, 30 * time.Minute},
		"missing":   {map[string]any{}, minInterval},
		"negative":  {map[string]any{"interval": -5}, minInterval},
		"overflows": {map[string]any{"interval": int64(1) << 62}, maxInterval},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			trackerURL, _ := startHTTPTracker(t, http.StatusOK, encode(t, test.reply))
			reply, err := Announce(t.Context(), trackerURL, request)
			if err != nil {
				t.Fatalf("Announce() error = %v", err)
			}
			if reply.Interval != test.want {
				t.Errorf("Announce() interval = %v, want %v", reply.Interval, test.want)
			}
		})
	}
}

func TestAnnounceReportsFailures(t *testing.T) {
	tests := map[string]struct {
		status int
		body   string
		want   string
	}{
		"refused by the tracker": {http.StatusOK, encode(t, map[string]any{"failure reason": "unknown torrent"}), "unknown torrent"},
		"control characters":     {http.StatusOK, encode(t, map[string]any{"failure reason": "\x1b[2J"}), `\x1b[2J`},
		"reply that's too large": {http.StatusOK, encode(t, map[string]any{"peers": strings.Repeat("abcdef", maxHTTPReplySize/6+1)}), "invalid reply"},
		"HTTP error":             {http.StatusNotFound, "nothing here", "404"},
		"not Bencode":            {http.StatusOK, "<html>", "invalid reply"},
		"part of a peer":         {http.StatusOK, encode(t, map[string]any{"peers": "12345"}), "invalid reply"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			trackerURL, _ := startHTTPTracker(t, test.status, test.body)
			_, err := Announce(t.Context(), trackerURL+"/?passkey=secret", request)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("Announce() error = %v, want one with %q", err, test.want)
			}
		})
	}
}

func TestAnnounceErrorsNameOnlyTheHost(t *testing.T) {
	server := httptest.NewServer(nil)
	host := strings.TrimPrefix(server.URL, "http://")
	server.Close()

	_, err := Announce(t.Context(), server.URL+"/?passkey=secret", request)
	if err == nil || !strings.Contains(err.Error(), host) || strings.Contains(err.Error(), "secret") {
		t.Errorf("Announce() error = %v, want one with %s and without the passkey", err, host)
	}
}

func TestAnnounceRejectsInvalidURLs(t *testing.T) {
	for _, trackerURL := range []string{"", "wss://a.test", "a.test/announce", "http://", "http://[", "udp://a.test"} {
		if _, err := Announce(t.Context(), trackerURL, request); err == nil {
			t.Errorf("Announce(%q) error = nil, want an error", trackerURL)
		}
	}
}

func TestAnnounceErrorsHideInvalidURLs(t *testing.T) {
	for _, trackerURL := range []string{"a.test/?passkey=secret", "http:///?passkey=secret", "http://[?passkey=secret"} {
		_, err := Announce(t.Context(), trackerURL, request)
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("Announce(%q) error = %v, want one without the passkey", trackerURL, err)
		}
	}
}

func TestAnnounceErrorsEscapeTheStatus(t *testing.T) {
	address := startRawServer(t, "HTTP/1.1 500 \x1b[31mred\r\nContent-Length: 0\r\n\r\n")
	_, err := Announce(t.Context(), "http://"+address, request)
	if err == nil || strings.Contains(err.Error(), "\x1b") {
		t.Errorf("Announce() error = %q, want one without control characters", err)
	}
}

// startRawServer returns the address of a server that sends reply to one client.
func startRawServer(t *testing.T, reply string) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		if _, err := http.ReadRequest(bufio.NewReader(conn)); err != nil {
			t.Errorf("ReadRequest() error = %v", err)
		}
		if _, err := io.WriteString(conn, reply); err != nil {
			t.Errorf("WriteString() error = %v", err)
		}
	}()
	t.Cleanup(func() {
		listener.Close()
		<-done
	})
	return listener.Addr().String()
}

func TestAnnounceStopsWhenCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		cancel()
		<-r.Context().Done()
	}))
	defer server.Close()
	if _, err := Announce(ctx, server.URL, request); !errors.Is(err, context.Canceled) {
		t.Errorf("Announce() error = %v, want %v", err, context.Canceled)
	}
}
