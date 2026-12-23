package peer

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"
)

// startMetadataPeer returns the address of a peer that supports extensions. After the
// handshakes, it sends messages and calls serve.
func startMetadataPeer(t *testing.T, messages string, serve func(conn net.Conn) error) netip.AddrPort {
	t.Helper()
	return startPeer(t, func(conn net.Conn) error {
		handshake := make([]byte, 68)
		if _, err := io.ReadFull(conn, handshake); err != nil {
			return err
		}
		if handshake[25]&0x10 == 0 {
			return errors.New("client doesn't support extensions")
		}
		remote := []byte(handshakeText(infoHash))
		remote[25] = 0x10
		if err := write(conn, string(remote), messages); err != nil {
			return err
		}
		if err := expect(conn, messageText(20, "\x00d1:md11:ut_metadatai1eee")); err != nil {
			return err
		}
		return serve(conn)
	})
}

// extensionHandshake offers metadata of size bytes, with the message type 3.
func extensionHandshake(size int) string {
	return messageText(20, fmt.Sprintf("\x00d1:md11:ut_metadatai3e6:ut_pexi1ee13:metadata_sizei%dee", size))
}

func metadataBlock(index int, block []byte) string {
	return messageText(20, fmt.Sprintf("\x01d8:msg_typei1e5:piecei%dee", index)+string(block))
}

func expectMetadataRequest(conn net.Conn, index int) error {
	return expect(conn, messageText(20, fmt.Sprintf("\x03d8:msg_typei0e5:piecei%dee", index)))
}

func fetch(t *testing.T, address netip.AddrPort) ([]byte, error) {
	t.Helper()
	return FetchInfo(t.Context(), address, infoHash, localID)
}

func TestFetchInfo(t *testing.T) {
	info := pieceContent(2*blockSize + 5)
	// The other messages of a peer can come at any time.
	messages := messageText(5, "\xff") + extensionHandshake(len(info)) + messageText(1, "")
	address := startMetadataPeer(t, messages, func(conn net.Conn) error {
		for index, begin := 0, 0; begin < len(info); index, begin = index+1, begin+blockSize {
			if err := expectMetadataRequest(conn, index); err != nil {
				return err
			}
			block := info[begin:min(begin+blockSize, len(info))]
			if err := write(conn,
				messageText(4, uint32Text(3)),
				messageText(20, "\x02d5:addedi1ee"),
				messageText(20, "\x01d8:msg_typei0e5:piecei0ee"),
				metadataBlock(index, block),
			); err != nil {
				return err
			}
		}
		return nil
	})
	fetched, err := fetch(t, address)
	if err != nil {
		t.Fatalf("FetchInfo() error = %v", err)
	}
	if !bytes.Equal(fetched, info) {
		t.Error("FetchInfo() returned other content than the peer sent")
	}
}

func TestFetchInfoRejectsInvalidReplies(t *testing.T) {
	tests := map[string]struct{ handshake, reply string }{
		"no metadata":         {messageText(20, "\x00d1:mdee"), ""},
		"disabled metadata":   {messageText(20, "\x00d1:md11:ut_metadatai0ee13:metadata_sizei10ee"), ""},
		"message type beyond": {messageText(20, "\x00d1:md11:ut_metadatai259ee13:metadata_sizei10ee"), ""},
		"no size":             {messageText(20, "\x00d1:md11:ut_metadatai3eee"), ""},
		"size 0":              {extensionHandshake(0), ""},
		"size beyond":         {extensionHandshake(maxInfoSize + 1), ""},
		"invalid handshake":   {messageText(20, "\x00x"), ""},
		"empty message":       {messageText(20, ""), ""},
		"huge handshake":      {messageText(20, "\x00d1:md11:ut_metadatai3ee13:metadata_sizei10e1:v100000:"+strings.Repeat("a", 100_000)+"e"), ""},
		"refusal":             {extensionHandshake(10), messageText(20, "\x01d8:msg_typei2e5:piecei0ee")},
		"other block":         {extensionHandshake(10), metadataBlock(1, make([]byte, 10))},
		"wrong size":          {extensionHandshake(10), metadataBlock(0, make([]byte, 9))},
		"invalid reply":       {extensionHandshake(10), messageText(20, "\x01x")},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			address := startMetadataPeer(t, test.handshake, func(conn net.Conn) error {
				if test.reply != "" {
					if err := expectMetadataRequest(conn, 0); err != nil {
						return err
					}
				}
				// The client must find the error itself.
				return errors.Join(write(conn, test.reply), waitForClose(conn))
			})
			if _, err := fetch(t, address); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
				t.Errorf("FetchInfo() error = %v, want one about the reply", err)
			}
		})
	}
}

func TestFetchInfoNeedsExtensions(t *testing.T) {
	address := startSharingPeer(t, waitForClose)
	if _, err := fetch(t, address); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("FetchInfo() error = %v, want one about extensions", err)
	}
}

func TestFetchInfoGivesUp(t *testing.T) {
	address := startMetadataPeer(t, extensionHandshake(10), func(conn net.Conn) error {
		for range 200 {
			// Other messages don't extend the wait.
			if write(conn, messageText(4, uint32Text(3))) != nil {
				break
			}
			time.Sleep(time.Millisecond)
		}
		return nil
	})
	conn, err := dial(t.Context(), address, infoHash, localID, extensionProtocol)
	if err != nil {
		t.Fatalf("dial() error = %v", err)
	}
	conn.blockTimeout = 20 * time.Millisecond
	_, err = conn.fetchInfo()
	conn.Close()
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("fetchInfo() error = %v, want %v", err, os.ErrDeadlineExceeded)
	}
}
