package download

import (
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"github.com/thirathawat/torrent-downloader/internal/metainfo"
)

// defaultPatience is how long a peer can take for a piece before another peer gets the
// same piece.
const defaultPatience = 10 * time.Second

// pieces decides which peer downloads which piece.
type pieces struct {
	info     metainfo.Info
	patience time.Duration

	mu      sync.Mutex
	isDone  []bool
	doneLen int64
	// takers are the pieces that peers are downloading.
	takers map[int]takers
}

// takers describes the peers that are downloading a piece.
type takers struct {
	count int
	since time.Time
}

func newPieces(info metainfo.Info, isDone []bool) *pieces {
	p := &pieces{info: info, patience: defaultPatience, isDone: slices.Clone(isDone), takers: map[int]takers{}}
	for index, done := range isDone {
		if done {
			p.doneLen += int64(info.Piece(index).Length)
		}
	}
	return p
}

// take returns a missing piece that a peer has, preferably one that no other peer is
// downloading. The caller must pass it to finish or release.
//
// So that a slow peer can't delay the end of the download, a piece can have one more
// peer each time that the patience runs out.
func (p *pieces) take(has func(index int) bool) (metainfo.Piece, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	repeated := -1
	start := 0
	if len(p.isDone) > 0 {
		// Clients that start at the same place would all need the same pieces.
		start = rand.IntN(len(p.isDone))
	}
	for i := range p.isDone {
		index := (start + i) % len(p.isDone)
		if p.isDone[index] || !has(index) {
			continue
		}
		taken, isTaken := p.takers[index]
		if !isTaken {
			return p.assign(index), true
		}
		if allowed := 1 + int(time.Since(taken.since)/p.patience); taken.count < allowed {
			repeated = index
		}
	}
	if repeated < 0 {
		return metainfo.Piece{}, false
	}
	return p.assign(repeated), true
}

func (p *pieces) assign(index int) metainfo.Piece {
	taken, ok := p.takers[index]
	if !ok {
		taken.since = time.Now()
	}
	taken.count++
	p.takers[index] = taken
	return p.info.Piece(index)
}

// needs reports whether a piece is missing that a peer has.
func (p *pieces) needs(has func(index int) bool) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for index, done := range p.isDone {
		if !done && has(index) {
			return true
		}
	}
	return false
}

// release gives back a piece that a peer didn't deliver. Another peer can have finished
// it meanwhile.
func (p *pieces) release(index int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	taken := p.takers[index]
	if taken.count <= 1 {
		delete(p.takers, index)
		return
	}
	taken.count--
	p.takers[index] = taken
}

// finish marks a piece as saved, and returns the number of bytes that are missing.
func (p *pieces) finish(index int) int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.takers, index)
	if !p.isDone[index] {
		p.isDone[index] = true
		p.doneLen += int64(p.info.Piece(index).Length)
	}
	return p.info.Length - p.doneLen
}

// done returns the number of bytes that are saved.
func (p *pieces) done() int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.doneLen
}
