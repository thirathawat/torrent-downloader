package peer

import (
	"fmt"

	"github.com/thirathawat/torrent-downloader/internal/metainfo"
)

type blockState byte

const (
	blockMissing blockState = iota
	blockRequested
	blockReceived
)

// pieceProgress is the state of the download of one piece from one peer.
type pieceProgress struct {
	pieceIndex uint32
	content    []byte
	blocks     []blockState
	requested  int
	received   int
}

func newPieceProgress(piece metainfo.Piece) *pieceProgress {
	return &pieceProgress{
		pieceIndex: uint32(piece.Index),
		content:    make([]byte, piece.Length),
		blocks:     make([]blockState, (piece.Length+blockSize-1)/blockSize),
	}
}

func (p *pieceProgress) isComplete() bool {
	return p.received == len(p.blocks)
}

// nextRequests returns the encoded requests that can be sent now, and marks their blocks
// as requested.
func (p *pieceProgress) nextRequests() []byte {
	var encoded []byte
	for number, state := range p.blocks {
		if p.requested == maxRequests {
			break
		}
		if state != blockMissing {
			continue
		}
		begin := number * blockSize
		encoded = appendRequest(encoded, p.pieceIndex, uint32(begin), uint32(len(p.block(begin))))
		p.blocks[number] = blockRequested
		p.requested++
	}
	return encoded
}

// block returns the part of the content that belongs to the block at begin.
func (p *pieceProgress) block(begin int) []byte {
	return p.content[begin:min(begin+blockSize, len(p.content))]
}

// forgetRequests makes the requested blocks missing again, because a peer drops the
// requests when it chokes the client.
func (p *pieceProgress) forgetRequests() {
	for number, state := range p.blocks {
		if state == blockRequested {
			p.blocks[number] = blockMissing
		}
	}
	p.requested = 0
}

// add stores the block in the payload of a message, and reports whether it was needed. A
// block that isn't needed can be a late reply to a request that was sent again.
func (p *pieceProgress) add(payload []byte) (bool, error) {
	received, err := parseBlock(payload)
	if err != nil {
		return false, err
	}
	if received.pieceIndex != p.pieceIndex {
		return false, nil
	}
	if int64(received.begin) >= int64(len(p.content)) || received.begin%blockSize != 0 {
		return false, fmt.Errorf("no block starts at %d", received.begin)
	}
	target := p.block(int(received.begin))
	if len(received.content) != len(target) {
		return false, fmt.Errorf("block has %d bytes, want %d", len(received.content), len(target))
	}

	number := received.begin / blockSize
	if p.blocks[number] == blockReceived {
		return false, nil
	}
	if p.blocks[number] == blockRequested {
		p.requested--
	}
	copy(target, received.content)
	p.blocks[number] = blockReceived
	p.received++
	return true, nil
}
