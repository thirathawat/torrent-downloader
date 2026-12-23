// Package swarmtest runs trackers and peers for tests.
package swarmtest

import (
	"context"
	"crypto/sha1"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/thirathawat/torrent-downloader/internal/bencode"
	"github.com/thirathawat/torrent-downloader/internal/metainfo"
)

// The types of messages.
const (
	messageUnchoke    = 1
	messageInterested = 2
	messageBitfield   = 5
	messageRequest    = 6
	messagePiece      = 7
	messageExtended   = 20
)

// Torrent is a torrent with a single file.
type Torrent struct {
	Info metainfo.Info
	// EncodedInfo is the info dictionary.
	EncodedInfo []byte
	Content     string
}

// NewTorrent returns a torrent of the file "test.bin" with content.
func NewTorrent(t *testing.T, content string, pieceLength int) Torrent {
	t.Helper()
	var hashes strings.Builder
	for piece := range slices.Chunk([]byte(content), pieceLength) {
		hash := sha1.Sum(piece)
		hashes.Write(hash[:])
	}
	encoded, err := bencode.Encode(map[string]any{
		"name": "test.bin", "length": len(content), "piece length": pieceLength, "pieces": hashes.String(),
	})
	if err != nil {
		t.Fatalf("Encode() error = %v", err)
	}
	info, err := metainfo.ParseInfo(encoded)
	if err != nil {
		t.Fatalf("ParseInfo() error = %v", err)
	}
	return Torrent{Info: info, EncodedInfo: encoded, Content: content}
}

// NewTorrentWithInfo returns a torrent that has only its hash and an info dictionary,
// which can be invalid.
func NewTorrentWithInfo(t *testing.T, info map[string]any) Torrent {
	t.Helper()
	encoded, err := bencode.Encode(info)
	if err != nil {
		t.Fatalf("Encode() error = %v", err)
	}
	return Torrent{Info: metainfo.Info{Hash: sha1.Sum(encoded)}, EncodedInfo: encoded}
}

// Peer shares pieces of a torrent, and its info dictionary.
type Peer struct {
	Torrent Torrent
	// Pieces are the indexes of the pieces that the peer has. Nil means all.
	Pieces []int
	// Reply returns the messages for a request, or an error to close the connection. Nil
	// means that the peer sends the content.
	Reply func(peer Peer, index, begin, length int) ([]byte, error)
}

// Start accepts connections until the test ends, and returns the address of the peer.
func (p Peer) Start(t *testing.T) netip.AddrPort {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	var connections sync.WaitGroup
	connections.Go(func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			connections.Go(func() {
				defer conn.Close()
				defer context.AfterFunc(t.Context(), func() { conn.Close() })()
				// The client closes connections at any time, so an error is normal.
				_ = p.serve(conn) //nolint:errcheck // See above.
			})
		}
	})
	t.Cleanup(func() {
		listener.Close()
		connections.Wait()
	})
	return listener.Addr().(*net.TCPAddr).AddrPort()
}

func (p Peer) serve(conn net.Conn) error {
	handshake := make([]byte, 68)
	if _, err := io.ReadFull(conn, handshake); err != nil {
		return err
	}
	copy(handshake[48:], "-XX0000-remote-peer!")
	if _, err := conn.Write(append(handshake, p.bitfield()...)); err != nil {
		return err
	}
	for {
		id, payload, err := readMessage(conn)
		if err != nil {
			return err
		}
		var reply []byte
		switch id {
		case messageExtended:
			reply, err = p.replyExtended(payload)
		case messageInterested:
			reply = Message(messageUnchoke, nil)
		case messageRequest:
			index, begin, length := number(payload), number(payload[4:]), number(payload[8:])
			if p.Reply != nil {
				reply, err = p.Reply(p, index, begin, length)
			} else {
				reply = p.Block(index, begin, length)
			}
		}
		if err != nil {
			return err
		}
		if _, err := conn.Write(reply); err != nil {
			return err
		}
	}
}

// replyExtended sends the info dictionary, which must fit in one block.
func (p Peer) replyExtended(payload []byte) ([]byte, error) {
	const handshakeType, requestType = 0, 3
	switch payload[0] {
	case handshakeType:
		handshake, err := bencode.Encode(map[string]any{
			"m": map[string]any{"ut_metadata": requestType}, "metadata_size": len(p.Torrent.EncodedInfo),
		})
		return Message(messageExtended, append([]byte{handshakeType}, handshake...)), err
	case requestType:
		header, err := bencode.Encode(map[string]any{"msg_type": 1, "piece": 0})
		// The client accepts blocks as type 1.
		return Message(messageExtended, slices.Concat([]byte{1}, header, p.Torrent.EncodedInfo)), err
	}
	return nil, fmt.Errorf("extended message has the type %d", payload[0])
}

func (p Peer) bitfield() []byte {
	bitfield := make([]byte, (p.Torrent.Info.PieceCount()+7)/8)
	for index := range p.Torrent.Info.PieceCount() {
		if p.Pieces == nil || slices.Contains(p.Pieces, index) {
			bitfield[index/8] |= 0x80 >> (index % 8)
		}
	}
	return Message(messageBitfield, bitfield)
}

// Block returns the message with a block.
func (p Peer) Block(index, begin, length int) []byte {
	payload := binary.BigEndian.AppendUint32(nil, uint32(index))
	payload = binary.BigEndian.AppendUint32(payload, uint32(begin))
	start := int(p.Torrent.Info.Piece(index).Offset) + begin
	return Message(messagePiece, append(payload, p.Torrent.Content[start:start+length]...))
}

// Message returns an encoded message.
func Message(id byte, payload []byte) []byte {
	message := binary.BigEndian.AppendUint32(nil, uint32(1+len(payload)))
	return append(append(message, id), payload...)
}

func readMessage(conn net.Conn) (id byte, payload []byte, err error) {
	size := make([]byte, 4)
	// Messages without content only keep the connection open.
	for number(size) == 0 {
		if _, err := io.ReadFull(conn, size); err != nil {
			return 0, nil, err
		}
	}
	body := make([]byte, number(size))
	if _, err := io.ReadFull(conn, body); err != nil {
		return 0, nil, err
	}
	return body[0], body[1:], nil
}

func number(data []byte) int {
	return int(binary.BigEndian.Uint32(data))
}

// Tracker is an HTTP tracker that names the same peers each time.
type Tracker struct {
	URL string

	mu       sync.Mutex
	requests []url.Values
}

// StartTracker runs a tracker until the test ends.
func StartTracker(t *testing.T, peers ...netip.AddrPort) *Tracker {
	t.Helper()
	var compact []byte
	for _, peer := range peers {
		compact = append(compact, peer.Addr().AsSlice()...)
		compact = binary.BigEndian.AppendUint16(compact, peer.Port())
	}
	return StartTrackerWithReply(t, map[string]any{"peers": string(compact)})
}

// StartTrackerWithReply runs a tracker that sends reply until the test ends.
func StartTrackerWithReply(t *testing.T, reply map[string]any) *Tracker {
	t.Helper()
	encoded, err := bencode.Encode(reply)
	if err != nil {
		t.Fatalf("Encode() error = %v", err)
	}
	tracker := &Tracker{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tracker.mu.Lock()
		defer tracker.mu.Unlock()
		tracker.requests = append(tracker.requests, r.URL.Query())
		// The client can cancel the request, so an error is normal.
		_, _ = w.Write(encoded) //nolint:errcheck // See above.
	}))
	t.Cleanup(server.Close)
	tracker.URL = server.URL + "/announce"
	return tracker
}

// Requests returns the parameters of the requests until now.
func (t *Tracker) Requests() []url.Values {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.requests)
}

// Events returns the events of the requests until now.
func (t *Tracker) Events() []string {
	var events []string
	for _, request := range t.Requests() {
		events = append(events, request.Get("event"))
	}
	return events
}
