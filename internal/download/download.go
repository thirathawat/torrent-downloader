// Package download downloads a torrent from several peers at the same time.
package download

import (
	"context"
	"errors"
	"net/netip"
	"sync/atomic"
	"time"

	"github.com/thirathawat/torrent-downloader/internal/metainfo"
	"github.com/thirathawat/torrent-downloader/internal/peer"
	"github.com/thirathawat/torrent-downloader/internal/storage"
)

// takeInterval is the time before a peer that has missing pieces asks for one again, if
// all of them have other peers.
const takeInterval = time.Second

// errComplete ends the work on a torrent when all pieces are saved.
var errComplete = errors.New("download is complete")

// Download is the download of a torrent.
type Download struct {
	torrent metainfo.Torrent
	peerID  peer.ID
	partial *storage.Partial
	pieces  *pieces
	// foundLen is the number of bytes from an earlier download.
	foundLen   int64
	peers      atomic.Int32
	retryDelay time.Duration
}

// Progress describes how far a download is.
type Progress struct {
	// Done and Total are in bytes.
	Done  int64
	Total int64
	// Peers is the number of connected peers.
	Peers int
}

// New returns a download that saves the pieces of torrent in partial. For each piece,
// found has true if it's already there.
func New(torrent metainfo.Torrent, peerID peer.ID, partial *storage.Partial, found []bool) *Download {
	pieces := newPieces(torrent.Info, found)
	return &Download{
		torrent:    torrent,
		peerID:     peerID,
		partial:    partial,
		pieces:     pieces,
		foundLen:   pieces.done(),
		retryDelay: defaultRetryDelay,
	}
}

// Progress returns the current progress. It can be called while Run runs.
func (d *Download) Progress() Progress {
	return Progress{Done: d.pieces.done(), Total: d.torrent.Info.Length, Peers: int(d.peers.Load())}
}

// Run downloads the missing pieces. It keeps trying until all pieces are saved, ctx is
// canceled, a piece can't be saved, or no tracker is available at the start.
func (d *Download) Run(ctx context.Context) error {
	if d.pieces.done() == d.torrent.Info.Length {
		return nil
	}
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	peers := swarm{
		infoHash:   d.torrent.Info.Hash,
		peerID:     d.peerID,
		trackers:   d.torrent.Trackers,
		retryDelay: d.retryDelay,
		progress: func() (downloaded, left int64) {
			done := d.pieces.done()
			return done - d.foundLen, d.torrent.Info.Length - done
		},
		visit: func(ctx context.Context, address netip.AddrPort) error {
			return d.downloadFrom(ctx, address, stop)
		},
	}
	if err := peers.run(ctx); !errors.Is(err, errComplete) {
		return err
	}
	return nil
}

// downloadFrom downloads pieces from the peer at address until the peer fails. It calls
// stop when the download is complete or can't continue.
func (d *Download) downloadFrom(ctx context.Context, address netip.AddrPort, stop context.CancelCauseFunc) error {
	conn, err := peer.Dial(ctx, address, d.torrent.Info.Hash, d.peerID, d.torrent.Info.PieceCount())
	if err != nil {
		return err
	}
	defer conn.Close()
	d.peers.Add(1)
	defer d.peers.Add(-1)

	for ctx.Err() == nil {
		piece, ok := d.pieces.take(conn.Has)
		if ok {
			if err := d.downloadPiece(conn, piece, stop); err != nil {
				return err
			}
			continue
		}
		if d.pieces.needs(conn.Has) {
			sleep(ctx, takeInterval)
			continue
		}
		if err := conn.WaitForPieces(); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (d *Download) downloadPiece(conn *peer.Conn, piece metainfo.Piece, stop context.CancelCauseFunc) error {
	content, err := conn.DownloadPiece(piece)
	if err == nil && !piece.Matches(content) {
		err = errUnwanted
	}
	if err != nil {
		d.pieces.release(piece.Index)
		return err
	}
	if err := d.partial.WritePiece(piece, content); err != nil {
		d.pieces.release(piece.Index)
		stop(err)
		return err
	}
	if left := d.pieces.finish(piece.Index); left == 0 {
		stop(errComplete)
	}
	return nil
}
