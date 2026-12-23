package download

import (
	"context"
	"crypto/sha1"
	"errors"
	"net/netip"

	"github.com/thirathawat/torrent-downloader/internal/metainfo"
	"github.com/thirathawat/torrent-downloader/internal/peer"
)

// FetchInfo gets the description of the torrent in magnet from peers. It keeps trying
// until a peer has it, ctx is canceled, or no tracker is available at the start.
func FetchInfo(ctx context.Context, magnet metainfo.Magnet, peerID peer.ID) (metainfo.Info, error) {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	fetched := make(chan []byte, 1)
	peers := swarm{
		infoHash:   magnet.InfoHash,
		peerID:     peerID,
		trackers:   magnet.Trackers,
		retryDelay: defaultRetryDelay,
		// The size isn't known yet, but trackers name no peers to a client that needs
		// nothing.
		progress: func() (downloaded, left int64) { return 0, 1 },
		visit: func(ctx context.Context, address netip.AddrPort) error {
			info, err := fetchInfoFrom(ctx, address, magnet.InfoHash, peerID)
			if err != nil {
				return err
			}
			select {
			case fetched <- info:
				stop(errComplete)
			default: // Another peer was faster.
			}
			return nil
		},
	}
	if err := peers.run(ctx); !errors.Is(err, errComplete) {
		return metainfo.Info{}, err
	}
	return metainfo.ParseInfo(<-fetched)
}

// fetchInfoFrom returns the encoded info dictionary with infoHash from the peer at
// address.
func fetchInfoFrom(ctx context.Context, address netip.AddrPort, infoHash metainfo.Hash, peerID peer.ID) ([]byte, error) {
	info, err := peer.FetchInfo(ctx, address, infoHash, peerID)
	if err != nil {
		return nil, err
	}
	if sha1.Sum(info) != infoHash {
		return nil, errUnwanted
	}
	return info, nil
}
