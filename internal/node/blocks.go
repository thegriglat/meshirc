package node

import (
	"context"

	"github.com/ipfs/boxo/blockservice"
	"github.com/ipfs/boxo/ipld/merkledag"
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

// Delete removes the block from the local blockstore, so it is no longer
// served to peers over bitswap.
func (b blockStore) Delete(ctx context.Context, c cid.Cid) error {
	return b.n.ipfs.bstore.DeleteBlock(ctx, c)
}

// DeleteFile removes the locally stored blocks of the UnixFS DAG rooted at
// root (as stored by AddFile or fetched by GetFile), so they are no longer
// served. Only local blocks are looked at, never the network; subtrees
// whose parent block is missing locally cannot be found and are left.
// Returns the number of blocks deleted.
func (n *Node) DeleteFile(ctx context.Context, root cid.Cid) (int, error) {
	offline := merkledag.NewDAGService(blockservice.New(n.ipfs.bstore, nil))
	var all []cid.Cid
	seen := map[cid.Cid]bool{}
	stack := []cid.Cid{root}
	for len(stack) > 0 {
		c := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[c] {
			continue
		}
		seen[c] = true
		has, err := n.ipfs.bstore.Has(ctx, c)
		if err != nil {
			return 0, err
		}
		if !has {
			continue
		}
		all = append(all, c)
		if c.Prefix().Codec == cid.Raw {
			continue // raw leaf: no links
		}
		nd, err := offline.Get(ctx, c)
		if err != nil {
			continue
		}
		for _, l := range nd.Links() {
			stack = append(stack, l.Cid)
		}
	}
	deleted := 0
	for _, c := range all {
		if err := n.ipfs.bstore.DeleteBlock(ctx, c); err != nil {
			return deleted, err
		}
		deleted++
	}
	return deleted, nil
}
