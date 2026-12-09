package node

// A minimal embedded IPFS peer: blockstore on the node datastore + bitswap +
// blockservice + merkledag + UnixFS import/export. This mirrors
// github.com/hsanjuan/ipfs-lite (Peer.New/AddFile/GetFile), which cannot be
// used directly: its latest release (v1.8.6) does not compile against
// go-libp2p-kad-dht v0.43 (dual.New dropped its context argument).

import (
	"context"
	"io"
	"time"

	"github.com/ipfs/boxo/bitswap"
	"github.com/ipfs/boxo/bitswap/client"
	"github.com/ipfs/boxo/bitswap/network/bsnet"
	"github.com/ipfs/boxo/blockservice"
	"github.com/ipfs/boxo/blockstore"
	chunk "github.com/ipfs/boxo/chunker"
	"github.com/ipfs/boxo/ipld/merkledag"
	"github.com/ipfs/boxo/ipld/unixfs/importer/balanced"
	"github.com/ipfs/boxo/ipld/unixfs/importer/helpers"
	ufsio "github.com/ipfs/boxo/ipld/unixfs/io"
	"github.com/ipfs/go-cid"
	"github.com/ipfs/go-datastore"
	ipld "github.com/ipfs/go-ipld-format"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/routing"
	mh "github.com/multiformats/go-multihash"
)

type ipfsPeer struct {
	bstore blockstore.Blockstore
	bserv  blockservice.BlockService
	dag    ipld.DAGService
}

// newIPFS builds the IPFS stack. providers may be nil (no DHT): bitswap then
// only asks directly connected peers.
func newIPFS(ctx context.Context, ds datastore.Batching, h host.Host, providers routing.ContentDiscovery) (*ipfsPeer, error) {
	bs := blockstore.NewBlockstore(ds, blockstore.WriteThrough(true))
	bs = blockstore.NewIdStore(bs)
	bs, err := blockstore.CachedBlockstore(ctx, bs, blockstore.DefaultCacheOpts())
	if err != nil {
		return nil, err
	}
	bswap := bitswap.New(ctx, bsnet.NewFromIpfsHost(h), providers, bs,
		bitswap.ProviderSearchDelay(time.Second),
		bitswap.EngineBlockstoreWorkerCount(32),
		bitswap.TaskWorkerCount(8),
		bitswap.EngineTaskWorkerCount(8),
		bitswap.MaxOutstandingBytesPerPeer(1<<20),
		bitswap.WithWantHaveReplaceSize(1024),
		// Ask every connected peer: our content lives with the peers we
		// are connected to for chat anyway.
		bitswap.WithClientOption(client.BroadcastControlEnable(false)),
	)
	bserv := blockservice.New(bs, bswap)
	return &ipfsPeer{
		bstore: bs,
		bserv:  bserv,
		dag:    merkledag.NewDAGService(bserv),
	}, nil
}

// addFile imports r as a balanced UnixFS DAG (CIDv1, sha2-256, raw leaves,
// default 256 KiB chunks).
func (p *ipfsPeer) addFile(ctx context.Context, r io.Reader) (cid.Cid, error) {
	prefix, err := merkledag.PrefixForCidVersion(1)
	if err != nil {
		return cid.Undef, err
	}
	prefix.MhType = mh.SHA2_256
	prefix.MhLength = -1
	dbp := helpers.DagBuilderParams{
		Dagserv:    &ctxDAG{ctx: ctx, DAGService: p.dag},
		RawLeaves:  true,
		Maxlinks:   helpers.DefaultLinksPerBlock,
		CidBuilder: &prefix,
	}
	dbh, err := dbp.New(chunk.DefaultSplitter(&ctxReader{ctx: ctx, r: r}))
	if err != nil {
		return cid.Undef, err
	}
	nd, err := balanced.Layout(dbh)
	if err != nil {
		return cid.Undef, err
	}
	return nd.Cid(), nil
}

func (p *ipfsPeer) getFile(ctx context.Context, c cid.Cid) (io.ReadCloser, error) {
	nd, err := p.dag.Get(ctx, c)
	if err != nil {
		return nil, err
	}
	return ufsio.NewDagReader(ctx, nd, merkledag.NewSession(ctx, p.dag))
}

// ctxReader makes the import abort when ctx is cancelled.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *ctxReader) Read(b []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(b)
}

// ctxDAG is a DAGService whose Add/AddMany ignore the importer's internal
// context.TODO() in favour of the caller's ctx.
type ctxDAG struct {
	ctx context.Context
	ipld.DAGService
}

func (d *ctxDAG) Add(_ context.Context, n ipld.Node) error { return d.DAGService.Add(d.ctx, n) }
func (d *ctxDAG) AddMany(_ context.Context, ns []ipld.Node) error {
	return d.DAGService.AddMany(d.ctx, ns)
}
