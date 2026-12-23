package peer

import (
	"crypto/rand"
	"errors"
	"io"

	"github.com/thirathawat/torrent-downloader/internal/metainfo"
)

const (
	protocolName  = "\x13BitTorrent protocol"
	reservedSize  = 8
	handshakeSize = len(protocolName) + reservedSize + len(metainfo.Hash{}) + len(ID{})
)

// idPrefix names the program and its version, in the form that most clients use.
const idPrefix = "-TD0001-"

// ID identifies a client to trackers and peers.
type ID [20]byte

// NewID returns the ID of this program with a random part.
func NewID() ID {
	var id ID
	random := id[copy(id[:], idPrefix):]
	_, _ = rand.Read(random) // It's documented never to return an error.
	return id
}

// exchangeHandshakes checks that the peer shares the torrent with infoHash.
func exchangeHandshakes(conn io.ReadWriter, infoHash metainfo.Hash, id ID) error {
	local := make([]byte, 0, handshakeSize)
	local = append(local, protocolName...)
	local = append(local, make([]byte, reservedSize)...)
	local = append(local, infoHash[:]...)
	local = append(local, id[:]...)
	if _, err := conn.Write(local); err != nil {
		return err
	}

	remote := make([]byte, handshakeSize)
	if _, err := io.ReadFull(conn, remote); err != nil {
		return err
	}
	if string(remote[:len(protocolName)]) != protocolName {
		return errors.New("peer uses another protocol")
	}
	if metainfo.Hash(remote[len(protocolName)+reservedSize:]) != infoHash {
		return errors.New("peer shares another torrent")
	}
	return nil
}
