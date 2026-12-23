package peer

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/thirathawat/torrent-downloader/internal/bencode"
	"github.com/thirathawat/torrent-downloader/internal/metainfo"
)

const (
	// maxInfoSize limits the size of info dictionaries. Reading one can take about 100
	// times its size in memory if it has many tiny values. A torrent with 200,000 pieces
	// and 20,000 files needs about 6 MiB.
	maxInfoSize = 16 << 20
	// maxExtendedSize limits the memory for reading a message, which is a multiple of its
	// size. The largest useful message has a block and a short header.
	maxExtendedSize = 4 * blockSize
)

const (
	metadataExtension = "ut_metadata"
	// localMetadataType is the type that peers must use in their metadata messages.
	localMetadataType = 1
)

// The kinds of metadata messages.
const (
	metadataRequest = 0
	metadataData    = 1
	metadataReject  = 2
)

// FetchInfo returns the encoded info dictionary of the torrent with infoHash from the
// peer at address. The content can be wrong, so the caller must compare it with the hash.
func FetchInfo(ctx context.Context, address netip.AddrPort, infoHash metainfo.Hash, id ID) ([]byte, error) {
	conn, err := dial(ctx, address, infoHash, id, extensionProtocol)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	return conn.fetchInfo()
}

func (c *Conn) fetchInfo() ([]byte, error) {
	offer := map[string]any{"m": map[string]any{metadataExtension: localMetadataType}}
	if err := c.requestExtended(extendedHandshake, offer); err != nil {
		return nil, err
	}
	remoteType, size, err := c.receiveMetadataOffer()
	if err != nil {
		return nil, fmt.Errorf("extension handshake: %w", err)
	}

	// The peer can claim any size, so the memory grows only with the received blocks.
	var info []byte
	for index := 0; len(info) < size; index++ {
		if err := c.requestExtended(remoteType, map[string]any{"msg_type": metadataRequest, "piece": index}); err != nil {
			return nil, err
		}
		block, err := c.receiveMetadataBlock(index)
		if err != nil {
			return nil, fmt.Errorf("metadata: %w", err)
		}
		if want := min(blockSize, size-len(info)); len(block) != want {
			return nil, fmt.Errorf("metadata block has %d bytes, want %d", len(block), want)
		}
		info = append(info, block...)
	}
	return info, nil
}

// extendedHandshake is the type of the message in which a peer lists its extensions.
const extendedHandshake = 0

// requestExtended sends a message, and gives the peer time for the reply.
func (c *Conn) requestExtended(extendedType byte, content map[string]any) error {
	encoded, err := bencode.Encode(content)
	if err != nil {
		return err
	}
	if err := c.write(appendMessage(nil, messageExtended, append([]byte{extendedType}, encoded...))); err != nil {
		return err
	}
	return c.conn.SetReadDeadline(time.Now().Add(c.blockTimeout))
}

// receiveExtended returns the dictionary in the next message with extendedType, and the
// bytes after it. It skips other messages.
func (c *Conn) receiveExtended(extendedType byte) (content bencode.Dict, rest []byte, err error) {
	for {
		received, err := c.messages.next()
		if err != nil {
			return nil, nil, err
		}
		if received.id != messageExtended {
			continue
		}
		if len(received.payload) == 0 {
			return nil, nil, errors.New("extended message has no type")
		}
		if received.payload[0] != extendedType {
			continue
		}
		if len(received.payload) > maxExtendedSize {
			return nil, nil, fmt.Errorf("extended message of %d bytes is too large", len(received.payload))
		}
		value, rest, err := bencode.ParsePrefix(received.payload[1:])
		if err != nil {
			return nil, nil, err
		}
		content, err := value.Dict()
		return content, rest, err
	}
}

// receiveMetadataOffer returns the type of messages in which the peer accepts requests
// for metadata, and the size of the metadata.
func (c *Conn) receiveMetadataOffer() (remoteType byte, size int, err error) {
	offer, _, err := c.receiveExtended(extendedHandshake)
	if err != nil {
		return 0, 0, err
	}
	extensions, err := offer.Dict("m")
	if err != nil {
		return 0, 0, err
	}
	extendedType, err := extensions.Int(metadataExtension)
	if err != nil {
		return 0, 0, err
	}
	if extendedType < 1 || extendedType > 255 {
		return 0, 0, errors.New("peer doesn't share metadata")
	}
	offered, err := offer.Int("metadata_size")
	if err != nil {
		return 0, 0, err
	}
	if offered < 1 || offered > maxInfoSize {
		return 0, 0, fmt.Errorf("metadata has %d bytes, want 1 to %d", offered, maxInfoSize)
	}
	return byte(extendedType), int(offered), nil
}

// receiveMetadataBlock returns the block at index. It's valid until the next message.
func (c *Conn) receiveMetadataBlock(index int) ([]byte, error) {
	for {
		header, block, err := c.receiveExtended(localMetadataType)
		if err != nil {
			return nil, err
		}
		kind, err := header.Int("msg_type")
		if err != nil {
			return nil, err
		}
		switch kind {
		case metadataReject:
			return nil, errors.New("peer refused the request")
		case metadataData:
			received, err := header.Int("piece")
			if err != nil {
				return nil, err
			}
			if received != int64(index) {
				return nil, fmt.Errorf("peer sent block %d, want %d", received, index)
			}
			return block, nil
		}
	}
}
