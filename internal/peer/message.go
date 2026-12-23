package peer

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// maxMessageSize limits the memory that a peer can make the client use. The largest
// messages tell which pieces a peer has, with 1 bit for each.
const maxMessageSize = 1 << 20

type messageID byte

const (
	messageChoke      messageID = 0
	messageUnchoke    messageID = 1
	messageInterested messageID = 2
	messageHave       messageID = 4
	messageBitfield   messageID = 5
	messageRequest    messageID = 6
	messagePiece      messageID = 7
	messageExtended   messageID = 20
)

type message struct {
	id      messageID
	payload []byte
}

func appendMessage(encoded []byte, id messageID, payload []byte) []byte {
	encoded = binary.BigEndian.AppendUint32(encoded, uint32(1+len(payload)))
	encoded = append(encoded, byte(id))
	return append(encoded, payload...)
}

// appendRequest encodes a request for length bytes of a piece, starting at begin.
func appendRequest(encoded []byte, pieceIndex, begin, length uint32) []byte {
	payload := binary.BigEndian.AppendUint32(nil, pieceIndex)
	payload = binary.BigEndian.AppendUint32(payload, begin)
	payload = binary.BigEndian.AppendUint32(payload, length)
	return appendMessage(encoded, messageRequest, payload)
}

// keepAlive is a message without a type.
var keepAlive = make([]byte, 4)

// messageReader reads messages into a buffer that it reuses.
type messageReader struct {
	source io.Reader
	buffer []byte
}

// next returns the next message and skips those without content, which only keep the
// connection open. The payload is valid until the next call.
func (r *messageReader) next() (message, error) {
	var size uint32
	for size == 0 {
		var prefix [4]byte
		if _, err := io.ReadFull(r.source, prefix[:]); err != nil {
			return message{}, err
		}
		size = binary.BigEndian.Uint32(prefix[:])
	}
	if size > maxMessageSize {
		return message{}, fmt.Errorf("message of %d bytes is too large", size)
	}

	if int(size) > len(r.buffer) {
		r.buffer = make([]byte, size)
	}
	body := r.buffer[:size]
	if _, err := io.ReadFull(r.source, body); err != nil {
		return message{}, err
	}
	return message{id: messageID(body[0]), payload: body[1:]}, nil
}

// block is a part of a piece.
type block struct {
	pieceIndex uint32
	begin      uint32
	content    []byte
}

func parseBlock(payload []byte) (block, error) {
	const headerSize = 8
	if len(payload) < headerSize {
		return block{}, errors.New("block has no position")
	}
	return block{
		pieceIndex: binary.BigEndian.Uint32(payload),
		begin:      binary.BigEndian.Uint32(payload[4:]),
		content:    payload[headerSize:],
	}, nil
}
