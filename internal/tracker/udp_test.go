package tracker

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"
)

const (
	testConnectionID = "CONNECTN"
	udpPeers         = "\x7f\x00\x00\x01\x1a\xe1"
)

// startUDPTracker returns the address of a tracker that sends the packets that reply
// returns for each request, and the requests it gets.
func startUDPTracker(t *testing.T, reply func(request []byte) [][]byte) (string, <-chan []byte) {
	t.Helper()
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ListenPacket() error = %v", err)
	}
	return serveUDPTracker(t, conn, reply)
}

func serveUDPTracker(t *testing.T, conn net.PacketConn, reply func(request []byte) [][]byte) (string, <-chan []byte) {
	t.Helper()
	requests := make(chan []byte, 10)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			buffer := make([]byte, 1000)
			size, sender, err := conn.ReadFrom(buffer)
			if err != nil {
				return
			}
			requests <- buffer[:size]
			for _, packet := range reply(buffer[:size]) {
				if _, err := conn.WriteTo(packet, sender); err != nil {
					t.Errorf("WriteTo() error = %v", err)
				}
			}
		}
	}()
	t.Cleanup(func() {
		if err := conn.Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
		<-done
	})
	return conn.LocalAddr().String(), requests
}

// udpReply returns the reply of a tracker with one peer.
func udpReply(request []byte) []byte {
	action, transaction := requestHeader(request)
	if action == 0 {
		return packet(0, transaction, testConnectionID)
	}
	return packet(1, transaction, "\x00\x00\x07\x08"+"\x00\x00\x00\x01"+"\x00\x00\x00\x02"+udpPeers)
}

func requestHeader(request []byte) (action uint32, transaction string) {
	return binary.BigEndian.Uint32(request[8:]), string(request[12:16])
}

func packet(action uint32, transaction, body string) []byte {
	return append(binary.BigEndian.AppendUint32(nil, action), transaction+body...)
}

func TestAnnounceOverUDP(t *testing.T) {
	address, requests := startUDPTracker(t, func(request []byte) [][]byte { return [][]byte{udpReply(request)} })
	reply, err := Announce(t.Context(), "udp://"+address+"/announce", request)
	if err != nil {
		t.Fatalf("Announce() error = %v", err)
	}
	if want := (Reply{Peers: addresses("127.0.0.1:6881"), Interval: 30 * time.Minute}); !reflect.DeepEqual(reply, want) {
		t.Errorf("Announce() = %v, want %v", reply, want)
	}

	connect := <-requests
	if want := "\x00\x00\x04\x17\x27\x10\x19\x80\x00\x00\x00\x00"; len(connect) != 16 || string(connect[:12]) != want {
		t.Errorf("connect request = %x, want %x and a transaction", connect, want)
	}
	announce := <-requests
	if len(announce) != 98 {
		t.Fatalf("announce request has %d bytes, want 98", len(announce))
	}
	_, transaction := requestHeader(announce)
	key := string(announce[88:92])
	want := testConnectionID + "\x00\x00\x00\x01" + transaction +
		string(request.InfoHash[:]) + string(request.PeerID[:]) +
		"\x00\x00\x00\x00\x00\x00\x00\x0a" + // Downloaded.
		"\x00\x00\x00\x00\x00\x00\x00\x0f" + // Left.
		"\x00\x00\x00\x00\x00\x00\x00\x00" + // Uploaded.
		"\x00\x00\x00\x02" + // Event.
		"\x00\x00\x00\x00" + // IP address.
		key +
		"\xff\xff\xff\xff" + // Number of peers.
		"\x1a\xe1" // Port.
	if string(announce) != want {
		t.Errorf("announce request =\n%s, want\n%s", hex.Dump(announce), hex.Dump([]byte(want)))
	}
}

func TestAnnounceOverUDPSendsTheEvent(t *testing.T) {
	for event, want := range map[Event]uint32{Regular: 0, Started: 2, Stopped: 3} {
		address, requests := startUDPTracker(t, func(request []byte) [][]byte { return [][]byte{udpReply(request)} })
		if _, err := Announce(t.Context(), "udp://"+address, Request{Event: event}); err != nil {
			t.Errorf("Announce() with event %d: error = %v", event, err)
			continue
		}
		<-requests
		if sent := binary.BigEndian.Uint32((<-requests)[80:]); sent != want {
			t.Errorf("Announce() with event %d sent %d, want %d", event, sent, want)
		}
	}
}

func TestAnnounceOverUDPWithIPv6(t *testing.T) {
	conn, err := net.ListenPacket("udp", "[::1]:0")
	if err != nil {
		t.Skipf("the system has no IPv6: %v", err)
	}
	const ipv6Peer = "\x20\x01\x0d\xb8\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x01\x1a\xe1"
	address, _ := serveUDPTracker(t, conn, func(request []byte) [][]byte {
		action, transaction := requestHeader(request)
		if action == 0 {
			return [][]byte{udpReply(request)}
		}
		return [][]byte{packet(1, transaction, strings.Repeat("\x00", 12)+ipv6Peer)}
	})
	reply, err := Announce(t.Context(), "udp://"+address, request)
	if err != nil {
		t.Fatalf("Announce() error = %v", err)
	}
	if want := addresses("[2001:db8::1]:6881"); !reflect.DeepEqual(reply.Peers, want) {
		t.Errorf("Announce() peers = %v, want %v", reply.Peers, want)
	}
}

func TestAnnounceOverUDPIgnoresOtherPackets(t *testing.T) {
	address, _ := startUDPTracker(t, func(request []byte) [][]byte {
		return [][]byte{{}, []byte("short"), packet(3, "\x00\x00\x00\x00", "not for this request"), udpReply(request)}
	})
	reply, err := Announce(t.Context(), "udp://"+address, request)
	if err != nil {
		t.Fatalf("Announce() error = %v", err)
	}
	if want := addresses("127.0.0.1:6881"); !reflect.DeepEqual(reply.Peers, want) {
		t.Errorf("Announce() peers = %v, want %v", reply.Peers, want)
	}
}

func TestAnnounceOverUDPSendsLostRequestsAgain(t *testing.T) {
	attempts := map[uint32]int{}
	address, _ := startUDPTracker(t, func(request []byte) [][]byte {
		action, _ := requestHeader(request)
		attempts[action]++
		if attempts[action] == 1 {
			return nil
		}
		return [][]byte{udpReply(request)}
	})
	reply, err := announceUDP(t.Context(), address, request, []time.Duration{20 * time.Millisecond, 10 * time.Second})
	if err != nil {
		t.Fatalf("announceUDP() error = %v", err)
	}
	if want := addresses("127.0.0.1:6881"); !reflect.DeepEqual(reply.Peers, want) {
		t.Errorf("announceUDP() peers = %v, want %v", reply.Peers, want)
	}
}

func TestAnnounceOverUDPGivesUp(t *testing.T) {
	address, requests := startUDPTracker(t, func([]byte) [][]byte { return nil })
	timeouts := []time.Duration{time.Millisecond, time.Millisecond}
	if _, err := announceUDP(t.Context(), address, request, timeouts); err == nil {
		t.Error("announceUDP() error = nil, want an error")
	}
	for range timeouts {
		<-requests
	}
}

func TestAnnounceOverUDPReportsFailures(t *testing.T) {
	tests := map[string]struct {
		connected, announced func(transaction string) []byte
		want                 string
	}{
		"refused connection": {
			connected: func(transaction string) []byte { return packet(3, transaction, "go away") },
			want:      "go away",
		},
		"control characters": {
			connected: func(transaction string) []byte { return packet(3, transaction, "\x1b[2J") },
			want:      `\x1b[2J`,
		},
		"refused announce": {
			announced: func(transaction string) []byte { return packet(3, transaction, "unknown torrent") },
			want:      "unknown torrent",
		},
		"wrong action": {
			announced: func(transaction string) []byte { return packet(2, transaction, strings.Repeat("x", 12)) },
			want:      "invalid reply",
		},
		"short connection reply": {
			connected: func(transaction string) []byte { return packet(0, transaction, "short") },
			want:      "invalid reply",
		},
		"short announce reply": {
			announced: func(transaction string) []byte { return packet(1, transaction, "short") },
			want:      "invalid reply",
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			address, _ := startUDPTracker(t, func(request []byte) [][]byte {
				action, transaction := requestHeader(request)
				if action == 0 && test.connected != nil {
					return [][]byte{test.connected(transaction)}
				}
				if action == 1 && test.announced != nil {
					return [][]byte{test.announced(transaction)}
				}
				return [][]byte{udpReply(request)}
			})
			_, err := Announce(t.Context(), "udp://"+address, request)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("Announce() error = %v, want one with %q", err, test.want)
			}
		})
	}
}

func TestAnnounceOverUDPStopsWhenCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	address, _ := startUDPTracker(t, func([]byte) [][]byte {
		cancel()
		return nil
	})
	if _, err := Announce(ctx, "udp://"+address, request); !errors.Is(err, context.Canceled) {
		t.Errorf("Announce() error = %v, want %v", err, context.Canceled)
	}
}
