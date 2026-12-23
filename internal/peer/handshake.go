package peer

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"

	"github.com/thirathawat/torrent-downloader/internal/metainfo"
)

const (
	protocolName  = "\x13BitTorrent protocol"
	reservedSize  = 8
	handshakeSize = len(protocolName) + reservedSize + len(metainfo.Hash{}) + len(ID{})
)

// features are the reserved bytes, in which a peer sets a bit for each feature that it
// supports.
type features uint64

const (
	noFeatures        features = 0
	extensionProtocol features = 1 << 20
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

// exchangeHandshakes checks that the peer shares the torrent with infoHash, and that it
// supports the needed features.
func exchangeHandshakes(conn io.ReadWriter, infoHash metainfo.Hash, id ID, needed features) error {
	local := make([]byte, 0, handshakeSize)
	local = append(local, protocolName...)
	local = binary.BigEndian.AppendUint64(local, uint64(needed))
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
	if supported := features(binary.BigEndian.Uint64(remote[len(protocolName):])); supported&needed != needed {
		return errors.New("peer doesn't support the needed features")
	}
	return nil
}
