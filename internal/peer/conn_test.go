package peer

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/thirathawat/torrent-downloader/internal/metainfo"
)

var (
	infoHash = metainfo.Hash([]byte("the hash of the info"))
	localID  = ID([]byte("-TD0000-local-client"))
)

// startPeer returns the address of a peer that handles one connection with serve. The
// test fails if serve returns an error.
func startPeer(t *testing.T, serve func(conn net.Conn) error) netip.AddrPort {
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
		if err := serve(conn); err != nil {
			t.Errorf("peer: %v", err)
		}
	}()
	t.Cleanup(func() {
		listener.Close()
		<-done
	})
	return listener.Addr().(*net.TCPAddr).AddrPort()
}

// startSharingPeer is like startPeer, but calls serve after a valid handshake.
func startSharingPeer(t *testing.T, serve func(conn net.Conn) error) netip.AddrPort {
	t.Helper()
	return startPeer(t, func(conn net.Conn) error {
		if _, err := io.CopyN(io.Discard, conn, 68); err != nil {
			return err
		}
		if _, err := io.WriteString(conn, handshakeText(infoHash)); err != nil {
			return err
		}
		return serve(conn)
	})
}

func handshakeText(hash metainfo.Hash) string {
	return "\x13BitTorrent protocol" + strings.Repeat("\x00", 8) + string(hash[:]) + "-XX0000-remote-peer!"
}

func connect(t *testing.T, address netip.AddrPort, pieceCount int) *Conn {
	t.Helper()
	conn, err := Dial(t.Context(), address, infoHash, localID, pieceCount)
	if err != nil {
		t.Fatalf("Dial() error = %v", err)
	}
	t.Cleanup(conn.Close)
	return conn
}

func write(conn net.Conn, messages ...string) error {
	_, err := io.WriteString(conn, strings.Join(messages, ""))
	return err
}

func messageText(id byte, payload string) string {
	length := binary.BigEndian.AppendUint32(nil, uint32(1+len(payload)))
	return string(length) + string(id) + payload
}

func uint32Text(numbers ...int) string {
	var text []byte
	for _, number := range numbers {
		text = binary.BigEndian.AppendUint32(text, uint32(number))
	}
	return string(text)
}

func blockText(index, begin int, block []byte) string {
	return messageText(7, uint32Text(index, begin)+string(block))
}

type blockRequest struct{ index, begin, length int }

// readRequest returns the next request, and skips other messages.
func readRequest(conn net.Conn) (blockRequest, error) {
	for {
		var length [4]byte
		if _, err := io.ReadFull(conn, length[:]); err != nil {
			return blockRequest{}, err
		}
		body := make([]byte, binary.BigEndian.Uint32(length[:]))
		if _, err := io.ReadFull(conn, body); err != nil {
			return blockRequest{}, err
		}
		if len(body) == 13 && body[0] == 6 {
			field := func(offset int) int { return int(binary.BigEndian.Uint32(body[offset:])) }
			return blockRequest{field(1), field(5), field(9)}, nil
		}
	}
}

func readRequests(conn net.Conn, count int) ([]blockRequest, error) {
	requests := make([]blockRequest, count)
	for i := range requests {
		var err error
		if requests[i], err = readRequest(conn); err != nil {
			return nil, err
		}
	}
	return requests, nil
}

// allowRequests unchokes the client after it said that it's interested.
func allowRequests(conn net.Conn) error {
	if err := expect(conn, messageText(2, "")); err != nil {
		return err
	}
	return write(conn, messageText(1, ""))
}

// expect returns an error if the next bytes from the client aren't want.
func expect(conn net.Conn, want string) error {
	received := make([]byte, len(want))
	if _, err := io.ReadFull(conn, received); err != nil {
		return err
	}
	if string(received) != want {
		return fmt.Errorf("client sent %q, want %q", received, want)
	}
	return nil
}

func waitForClose(conn net.Conn) error {
	_, err := io.Copy(io.Discard, conn)
	return err
}

// pieceContent returns length bytes that differ between blocks.
func pieceContent(length int) []byte {
	content := make([]byte, length)
	for i := range content {
		content[i] = byte(i/blockSize + i)
	}
	return content
}

func TestDialExchangesHandshakes(t *testing.T) {
	received := make(chan string, 1)
	address := startPeer(t, func(conn net.Conn) error {
		handshake := make([]byte, 68)
		if _, err := io.ReadFull(conn, handshake); err != nil {
			return err
		}
		received <- string(handshake)
		return write(conn, handshakeText(infoHash))
	})
	connect(t, address, 1)

	want := "\x13BitTorrent protocol" + strings.Repeat("\x00", 8) + string(infoHash[:]) + string(localID[:])
	if handshake := <-received; handshake != want {
		t.Errorf("Dial() sent %q, want %q", handshake, want)
	}
}

func TestDialRejectsOtherPeers(t *testing.T) {
	tests := map[string]string{
		"other protocol": "HTTP/1.1 400 Bad Request\r\n" + strings.Repeat(" ", 68),
		"other torrent":  handshakeText(metainfo.Hash([]byte("another hash of info"))),
		"cut off":        handshakeText(infoHash)[:50],
	}
	for name, handshake := range tests {
		t.Run(name, func(t *testing.T) {
			address := startPeer(t, func(conn net.Conn) error {
				if _, err := io.CopyN(io.Discard, conn, 68); err != nil {
					return err
				}
				return write(conn, handshake)
			})
			if conn, err := Dial(t.Context(), address, infoHash, localID, 1); err == nil {
				conn.Close()
				t.Error("Dial() error = nil, want an error")
			}
		})
	}
}

func TestWaitForPieces(t *testing.T) {
	address := startSharingPeer(t, func(conn net.Conn) error {
		return errors.Join(
			write(conn, "\x00\x00\x00\x00", messageText(99, "unknown"), messageText(5, "\xa0\x40")),
			write(conn, messageText(4, uint32Text(3))),
			waitForClose(conn),
		)
	})
	conn := connect(t, address, 10)
	if conn.Has(0) {
		t.Error("Has(0) = true before the first message, want false")
	}

	if err := conn.WaitForPieces(); err != nil {
		t.Fatalf("WaitForPieces() error = %v", err)
	}
	if pieces, want := knownPieces(conn, 10), []int{0, 2, 9}; !slices.Equal(pieces, want) {
		t.Errorf("after WaitForPieces(), Has() is true for %v, want %v", pieces, want)
	}
	if err := conn.WaitForPieces(); err != nil {
		t.Fatalf("WaitForPieces() error = %v", err)
	}
	if pieces, want := knownPieces(conn, 10), []int{0, 2, 3, 9}; !slices.Equal(pieces, want) {
		t.Errorf("after WaitForPieces(), Has() is true for %v, want %v", pieces, want)
	}
}

// knownPieces returns the pieces that the peer has, out of count pieces.
func knownPieces(conn *Conn, count int) []int {
	var pieces []int
	for index := range count {
		if conn.Has(index) {
			pieces = append(pieces, index)
		}
	}
	return pieces
}

func TestWaitForPiecesRejectsInvalidMessages(t *testing.T) {
	tests := map[string]string{
		"short bitfield":       messageText(5, "\xff"),
		"long bitfield":        messageText(5, "\xff\xc0\x00"),
		"piece out of range":   messageText(4, uint32Text(10)),
		"spare bits":           messageText(5, "\xff\xe0"),
		"huge piece index":     messageText(4, "\xff\xff\xff\xff"),
		"short have":           messageText(4, "\x00"),
		"connection that ends": "",
	}
	for name, message := range tests {
		t.Run(name, func(t *testing.T) {
			address := startSharingPeer(t, func(conn net.Conn) error { return write(conn, message) })
			if err := connect(t, address, 10).WaitForPieces(); err == nil {
				t.Error("WaitForPieces() error = nil, want an error")
			}
		})
	}
}

func TestWaitForPiecesLimitsTheMessageSize(t *testing.T) {
	address := startSharingPeer(t, func(conn net.Conn) error {
		return errors.Join(write(conn, uint32Text(maxMessageSize+1)), waitForClose(conn))
	})
	conn := connect(t, address, 1)
	conn.idleTimeout = time.Second
	err := conn.WaitForPieces()
	conn.Close()
	if err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("WaitForPieces() error = %v, want one about the size", err)
	}
}

func TestWaitForPiecesKeepsTheConnectionAlive(t *testing.T) {
	address := startSharingPeer(t, func(conn net.Conn) error {
		return errors.Join(expect(conn, "\x00\x00\x00\x00"), write(conn, messageText(4, uint32Text(0))))
	})
	conn := connect(t, address, 1)
	conn.idleTimeout = time.Second
	err := conn.WaitForPieces()
	conn.Close()
	if err != nil {
		t.Errorf("WaitForPieces() error = %v", err)
	}
}

func TestWaitForPiecesGivesUp(t *testing.T) {
	address := startSharingPeer(t, func(conn net.Conn) error {
		if err := write(conn, messageText(4, uint32Text(0))); err != nil {
			return err
		}
		// Messages without another piece don't extend the wait.
		for range 200 {
			if write(conn, "\x00\x00\x00\x00", messageText(4, uint32Text(0)), messageText(5, "\x80")) != nil {
				break
			}
			time.Sleep(time.Millisecond)
		}
		return nil
	})
	conn := connect(t, address, 1)
	if err := conn.WaitForPieces(); err != nil {
		t.Fatalf("WaitForPieces() error = %v", err)
	}
	conn.idleTimeout = 20 * time.Millisecond
	if err := conn.WaitForPieces(); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("WaitForPieces() error = %v, want %v", err, os.ErrDeadlineExceeded)
	}
}

func TestDownloadPiece(t *testing.T) {
	content := pieceContent(2*blockSize + 5)
	address := startSharingPeer(t, func(conn net.Conn) error {
		if err := allowRequests(conn); err != nil {
			return err
		}
		requests, err := readRequests(conn, 3)
		if err != nil {
			return err
		}
		want := []blockRequest{{4, 0, blockSize}, {4, blockSize, blockSize}, {4, 2 * blockSize, 5}}
		for i := range want {
			if requests[i] != want[i] {
				t.Errorf("request %d = %v, want %v", i, requests[i], want[i])
			}
		}
		// The order can differ from that of the requests, and blocks can come twice or
		// belong to another piece.
		return write(conn,
			blockText(3, 0, make([]byte, blockSize)),
			blockText(4, 2*blockSize, content[2*blockSize:]),
			blockText(4, 2*blockSize, make([]byte, 5)),
			messageText(4, uint32Text(7)),
			blockText(4, 0, content[:blockSize]),
			blockText(4, blockSize, content[blockSize:2*blockSize]),
		)
	})
	conn := connect(t, address, 8)
	downloaded, err := conn.DownloadPiece(metainfo.Piece{Index: 4, Length: len(content)})
	if err != nil {
		t.Fatalf("DownloadPiece() error = %v", err)
	}
	if !bytes.Equal(downloaded, content) {
		t.Error("DownloadPiece() returned other content than the peer sent")
	}
	if !conn.Has(7) {
		t.Error("Has(7) = false after the peer announced the piece, want true")
	}
}

func TestDownloadPieceLimitsPendingRequests(t *testing.T) {
	content := pieceContent((maxRequests + 1) * blockSize)
	address := startSharingPeer(t, func(conn net.Conn) error {
		if err := allowRequests(conn); err != nil {
			return err
		}
		if _, err := readRequests(conn, maxRequests); err != nil {
			return err
		}
		if err := conn.SetReadDeadline(time.Now().Add(20 * time.Millisecond)); err != nil {
			return err
		}
		if request, err := readRequest(conn); err == nil {
			t.Errorf("DownloadPiece() sent %v before a reply to the first %d requests", request, maxRequests)
		}
		if err := errors.Join(conn.SetReadDeadline(time.Time{}), write(conn, blockText(0, 0, content[:blockSize]))); err != nil {
			return err
		}
		if _, err := readRequest(conn); err != nil {
			return err
		}
		for begin := blockSize; begin < len(content); begin += blockSize {
			if err := write(conn, blockText(0, begin, content[begin:begin+blockSize])); err != nil {
				return err
			}
		}
		return nil
	})
	downloaded, err := connect(t, address, 1).DownloadPiece(metainfo.Piece{Length: len(content)})
	if err != nil {
		t.Fatalf("DownloadPiece() error = %v", err)
	}
	if !bytes.Equal(downloaded, content) {
		t.Error("DownloadPiece() returned other content than the peer sent")
	}
}

func TestDownloadPieceContinuesAfterChoke(t *testing.T) {
	content := pieceContent((maxRequests + 2) * blockSize)
	address := startSharingPeer(t, func(conn net.Conn) error {
		if err := allowRequests(conn); err != nil {
			return err
		}
		if _, err := readRequests(conn, maxRequests); err != nil {
			return err
		}
		if err := write(conn, blockText(0, blockSize, content[blockSize:2*blockSize])); err != nil {
			return err
		}
		if _, err := readRequest(conn); err != nil {
			return err
		}
		if err := write(conn, messageText(0, ""), messageText(1, "")); err != nil {
			return err
		}
		// The client requests all blocks again that didn't arrive, and no others.
		for range maxRequests + 1 {
			request, err := readRequest(conn)
			if err != nil {
				return err
			}
			if request.begin == blockSize {
				t.Error("DownloadPiece() requested a block again that it had")
			}
			if err := write(conn, blockText(0, request.begin, content[request.begin:request.begin+request.length])); err != nil {
				return err
			}
		}
		return nil
	})
	downloaded, err := connect(t, address, 1).DownloadPiece(metainfo.Piece{Length: len(content)})
	if err != nil {
		t.Fatalf("DownloadPiece() error = %v", err)
	}
	if !bytes.Equal(downloaded, content) {
		t.Error("DownloadPiece() returned other content than the peer sent")
	}
}

func TestDownloadPieceFromASlowPeer(t *testing.T) {
	content := pieceContent(10 * blockSize)
	address := startSharingPeer(t, func(conn net.Conn) error {
		if err := allowRequests(conn); err != nil {
			return err
		}
		for begin := 0; begin < len(content); begin += blockSize {
			time.Sleep(30 * time.Millisecond)
			if err := write(conn, blockText(0, begin, content[begin:begin+blockSize])); err != nil {
				return err
			}
		}
		return waitForClose(conn)
	})
	conn := connect(t, address, 1)
	// The piece takes longer than both, but each block is in time.
	conn.blockTimeout, conn.idleTimeout = 200*time.Millisecond, 200*time.Millisecond
	_, err := conn.DownloadPiece(metainfo.Piece{Length: len(content)})
	conn.Close()
	if err != nil {
		t.Errorf("DownloadPiece() error = %v", err)
	}
}

func TestDownloadPieceRejectsInvalidBlocks(t *testing.T) {
	tests := map[string]string{
		"no offset":     messageText(7, uint32Text(0)),
		"wrong size":    blockText(0, 0, make([]byte, 9)),
		"wrong offset":  blockText(0, 1, make([]byte, 9)),
		"offset beyond": blockText(0, 1<<31, make([]byte, 10)),
	}
	for name, message := range tests {
		t.Run(name, func(t *testing.T) {
			address := startSharingPeer(t, func(conn net.Conn) error {
				if err := write(conn, messageText(1, "")); err != nil {
					return err
				}
				if _, err := readRequest(conn); err != nil {
					return err
				}
				return write(conn, message)
			})
			if _, err := connect(t, address, 1).DownloadPiece(metainfo.Piece{Length: 10}); err == nil {
				t.Error("DownloadPiece() error = nil, want an error")
			}
		})
	}
}

func TestDownloadPieceGivesUp(t *testing.T) {
	const long = time.Hour
	tests := map[string]struct {
		messages                  string
		blockTimeout, idleTimeout time.Duration
	}{
		"when the peer never unchokes":    {"", long, 20 * time.Millisecond},
		"when the peer unchokes too late": {messageText(1, ""), long, 20 * time.Millisecond},
		"when the peer sends no block":    {messageText(1, ""), 20 * time.Millisecond, long},
		"when the peer chokes for too long": {
			messageText(1, "") + messageText(0, ""), long, 20 * time.Millisecond,
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			address := startSharingPeer(t, func(conn net.Conn) error {
				return errors.Join(write(conn, test.messages), waitForClose(conn))
			})
			conn := connect(t, address, 1)
			conn.blockTimeout, conn.idleTimeout = test.blockTimeout, test.idleTimeout
			_, err := conn.DownloadPiece(metainfo.Piece{Length: 10})
			conn.Close()
			if err == nil {
				t.Error("DownloadPiece() error = nil, want an error")
			}
		})
	}
}

func TestDownloadPieceGivesUpWithoutProgress(t *testing.T) {
	address := startSharingPeer(t, func(conn net.Conn) error {
		oldBlock, otherBlock := blockText(0, 0, make([]byte, blockSize)), blockText(1, 0, make([]byte, blockSize))
		for range 200 {
			if write(conn, messageText(1, ""), oldBlock, otherBlock, messageText(0, "")) != nil {
				break
			}
			time.Sleep(time.Millisecond)
		}
		return nil
	})
	conn := connect(t, address, 1)
	conn.idleTimeout = 50 * time.Millisecond
	_, err := conn.DownloadPiece(metainfo.Piece{Length: 2 * blockSize})
	conn.Close()
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("DownloadPiece() error = %v, want %v", err, os.ErrDeadlineExceeded)
	}
}

func TestCancelClosesTheConnection(t *testing.T) {
	address := startSharingPeer(t, waitForClose)
	ctx, cancel := context.WithCancel(t.Context())
	conn, err := Dial(ctx, address, infoHash, localID, 1)
	if err != nil {
		t.Fatalf("Dial() error = %v", err)
	}
	defer conn.Close()
	time.AfterFunc(10*time.Millisecond, cancel)
	if err := conn.WaitForPieces(); err == nil {
		t.Error("WaitForPieces() error = nil after the context was canceled, want an error")
	}
}

func TestNewID(t *testing.T) {
	first, second := NewID(), NewID()
	if first == second {
		t.Errorf("NewID() returned %q twice", first)
	}
	if !strings.HasPrefix(string(first[:]), "-TD") {
		t.Errorf("NewID() = %q, want it to start with -TD", first)
	}
}
