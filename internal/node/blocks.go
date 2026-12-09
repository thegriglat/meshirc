package node

import (
	"context"

	blocks "github.com/ipfs/go-block-format"
	"github.com/ipfs/go-cid"
	mh "github.com/multiformats/go-multihash"
)

// blockStore implements mlog.BlockStore on top of the IPFS blockservice:
// raw blocks addressed by CIDv1 (raw codec, sha2-256).
type blockStore struct{ n *Node }

func (b blockStore) Put(ctx context.Context, data []byte) (cid.Cid, error) {
	h, err := mh.Sum(data, mh.SHA2_256, -1)
	if err != nil {
		return cid.Undef, err
	}
	c := cid.NewCidV1(cid.Raw, h)
	blk, err := blocks.NewBlockWithCid(data, c)
	if err != nil {
		return cid.Undef, err
	}
	if err := b.n.ipfs.bserv.AddBlock(ctx, blk); err != nil {
		return cid.Undef, err
	}
	return c, nil
}

func (b blockStore) Get(ctx context.Context, c cid.Cid) ([]byte, error) {
	blk, err := b.n.ipfs.bserv.GetBlock(ctx, c)
	if err != nil {
		return nil, err
	}
	return blk.RawData(), nil
}

func (b blockStore) Has(ctx context.Context, c cid.Cid) (bool, error) {
	return b.n.ipfs.bstore.Has(ctx, c)
}
