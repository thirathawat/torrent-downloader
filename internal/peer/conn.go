// Package peer downloads pieces, and the description of a torrent, from other clients that
// share the torrent.
package peer

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"

	"github.com/thirathawat/torrent-downloader/internal/metainfo"
)

const (
	dialTimeout = 10 * time.Second
	// defaultBlockTimeout is for a peer that owes the client a block.
	defaultBlockTimeout = 30 * time.Second
	// defaultIdleTimeout is for a peer that doesn't bring the client forward, for
	// example because it answers other clients first. Peers close connections without
	// messages after the same time.
	defaultIdleTimeout = 2 * time.Minute
)

const (
	// blockSize is the largest size that all peers accept in a request.
	blockSize = 16 << 10
	// maxRequests is the number of requests that wait for a block at the same time, so
	// that a peer always has something to send.
	maxRequests = 64
)

// Conn is a connection to a peer. Apart from Close, its methods can't be used at the
// same time. After an error, the only use of a connection is to close it.
type Conn struct {
	conn         net.Conn
	messages     messageReader
	stopWatching func() bool

	blockTimeout time.Duration
	idleTimeout  time.Duration

	pieceCount int
	// bitfield has a bit for each piece that the peer has, starting with the highest
	// bit of the first byte.
	bitfield     []byte
	isInterested bool
	isChoked     bool // The peer doesn't answer requests.
}

// Dial connects to the peer at address, which must share the torrent with infoHash and
// pieceCount pieces. Canceling ctx closes the connection, also after Dial returns.
func Dial(ctx context.Context, address netip.AddrPort, infoHash metainfo.Hash, id ID, pieceCount int) (*Conn, error) {
	c, err := dial(ctx, address, infoHash, id, noFeatures)
	if err != nil {
		return nil, err
	}
	c.pieceCount = pieceCount
	c.bitfield = make([]byte, (pieceCount+7)/8)
	return c, nil
}

// dial returns a connection that doesn't know the pieces of the torrent.
func dial(ctx context.Context, address netip.AddrPort, infoHash metainfo.Hash, id ID, needed features) (*Conn, error) {
	dialer := net.Dialer{Timeout: dialTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", address.String())
	if err != nil {
		return nil, err
	}
	c := &Conn{
		conn:         conn,
		messages:     messageReader{source: bufio.NewReaderSize(conn, 4*blockSize)},
		stopWatching: context.AfterFunc(ctx, func() { conn.Close() }),
		blockTimeout: defaultBlockTimeout,
		idleTimeout:  defaultIdleTimeout,
		isChoked:     true,
	}
	if err := c.handshake(infoHash, id, needed); err != nil {
		c.Close()
		return nil, fmt.Errorf("handshake: %w", err)
	}
	return c, nil
}

func (c *Conn) handshake(infoHash metainfo.Hash, id ID, needed features) error {
	if err := c.conn.SetDeadline(time.Now().Add(dialTimeout)); err != nil {
		return err
	}
	return exchangeHandshakes(c.conn, infoHash, id, needed)
}

// Close closes the connection.
func (c *Conn) Close() {
	c.stopWatching()
	c.conn.Close()
}

// Has reports whether the peer has told the client that it has the piece at index.
func (c *Conn) Has(index int) bool {
	return c.bitfield[index/8]&(0x80>>(index%8)) != 0
}

// WaitForPieces waits until the peer tells the client about more pieces that it has.
func (c *Conn) WaitForPieces() error {
	// Peers close connections that they get no messages from.
	if err := c.write(keepAlive); err != nil {
		return err
	}
	if err := c.conn.SetReadDeadline(time.Now().Add(c.idleTimeout)); err != nil {
		return err
	}
	for before := bytes.Clone(c.bitfield); bytes.Equal(c.bitfield, before); {
		if _, err := c.receive(); err != nil {
			return err
		}
	}
	return nil
}

// DownloadPiece returns the content of piece, which the peer must have. The content can
// be wrong, so the caller must compare it with the hash.
func (c *Conn) DownloadPiece(piece metainfo.Piece) ([]byte, error) {
	if !c.isInterested {
		if err := c.write(appendMessage(nil, messageInterested, nil)); err != nil {
			return nil, err
		}
		c.isInterested = true
	}

	progress := newPieceProgress(piece)
	idleDeadline := time.Now().Add(c.idleTimeout)
	if err := c.continueDownload(progress, idleDeadline); err != nil {
		return nil, err
	}
	for !progress.isComplete() {
		wasChoked := c.isChoked
		received, err := c.receive()
		if err != nil {
			return nil, err
		}
		hasBlock := false
		if received.id == messagePiece {
			if hasBlock, err = progress.add(received.payload); err != nil {
				return nil, err
			}
		}
		if hasBlock {
			idleDeadline = time.Now().Add(c.idleTimeout)
		}
		if c.isChoked && !wasChoked {
			progress.forgetRequests()
		}
		if hasBlock || c.isChoked != wasChoked {
			if err := c.continueDownload(progress, idleDeadline); err != nil {
				return nil, err
			}
		}
	}
	return progress.content, nil
}

// continueDownload requests more blocks if the peer allows it, and gives the peer time
// for its next step. That's never after idleDeadline.
func (c *Conn) continueDownload(progress *pieceProgress, idleDeadline time.Time) error {
	if c.isChoked {
		return c.conn.SetReadDeadline(idleDeadline)
	}
	if requests := progress.nextRequests(); len(requests) > 0 {
		if err := c.write(requests); err != nil {
			return err
		}
	}
	deadline := time.Now().Add(c.blockTimeout)
	if idleDeadline.Before(deadline) {
		deadline = idleDeadline
	}
	return c.conn.SetReadDeadline(deadline)
}

func (c *Conn) write(messages []byte) error {
	if err := c.conn.SetWriteDeadline(time.Now().Add(c.blockTimeout)); err != nil {
		return err
	}
	_, err := c.conn.Write(messages)
	return err
}

// receive returns the next message, after it has updated what the client knows about
// the peer.
func (c *Conn) receive() (message, error) {
	received, err := c.messages.next()
	if err != nil {
		return message{}, err
	}
	switch received.id {
	case messageChoke:
		c.isChoked = true
	case messageUnchoke:
		c.isChoked = false
	case messageHave:
		err = c.addPiece(received.payload)
	case messageBitfield:
		err = c.addPieces(received.payload)
	}
	return received, err
}

func (c *Conn) addPiece(payload []byte) error {
	if len(payload) != 4 {
		return fmt.Errorf("piece index has %d bytes, want 4", len(payload))
	}
	index := binary.BigEndian.Uint32(payload)
	if int64(index) >= int64(c.pieceCount) {
		return fmt.Errorf("piece %d doesn't exist", index)
	}
	c.bitfield[index/8] |= 0x80 >> (index % 8)
	return nil
}

func (c *Conn) addPieces(bitfield []byte) error {
	if len(bitfield) != len(c.bitfield) {
		return fmt.Errorf("bitfield has %d bytes, want %d", len(bitfield), len(c.bitfield))
	}
	if used := c.pieceCount % 8; used > 0 && bitfield[len(bitfield)-1]<<used != 0 {
		return errors.New("bitfield has pieces that don't exist")
	}
	for i, pieces := range bitfield {
		c.bitfield[i] |= pieces
	}
	return nil
}
