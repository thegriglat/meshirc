// Package node wraps everything network-related into one object: a libp2p
// host (persistent identity, NAT traversal, relay, hole punching), a dual
// Kademlia DHT on the public IPFS network, mDNS for the LAN, gossipsub, an
// embedded IPFS peer (bitswap + UnixFS on a persistent datastore) and a direct-message
// stream protocol.
package node

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ipfs/boxo/ipns"
	"github.com/ipfs/go-cid"
	leveldb "github.com/ipfs/go-ds-leveldb"
	"github.com/libp2p/go-libp2p"
	dht "github.com/libp2p/go-libp2p-kad-dht"
	dual "github.com/libp2p/go-libp2p-kad-dht/dual"
	pubsub "github.com/libp2p/go-libp2p-pubsub"
	record "github.com/libp2p/go-libp2p-record"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/libp2p/go-libp2p/core/routing"
	"github.com/libp2p/go-libp2p/p2p/discovery/mdns"
	drouting "github.com/libp2p/go-libp2p/p2p/discovery/routing"
	"github.com/libp2p/go-libp2p/p2p/net/connmgr"
	ma "github.com/multiformats/go-multiaddr"
	manet "github.com/multiformats/go-multiaddr/net"

	"github.com/thegriglat/meshirc/internal/mlog"
)

// DMProtocol is the libp2p protocol id for direct messages.
const DMProtocol = "/meshirc/dm/1.0.0"

// MaxDirectSize is the maximum payload size of one direct message.
const MaxDirectSize = 64 << 10

// mdnsServiceName is the mDNS service tag used to find LAN peers.
const mdnsServiceName = "meshirc"

// Config configures a Node.
type Config struct {
	DataDir    string          // identity.key, ipfs datastore live here
	ListenPort int             // TCP+QUIC port; 0 = random
	Bootstrap  []peer.AddrInfo // nil = default public IPFS bootstrap peers
	NoMDNS     bool
	NoDHT      bool // tests: no public network at all
	// Logf receives diagnostic logs (discovery, connects). nil = discard.
	Logf func(format string, args ...any)
}

// TopicMsg is a message received on a gossipsub topic (own messages are
// filtered out). From is authenticated by gossipsub message signing.
type TopicMsg struct {
	From peer.ID
	Data []byte
}

// DirectMsg is a message received over DMProtocol.
type DirectMsg struct {
	From peer.ID
	Data []byte
}

// Topic is a joined gossipsub topic.
type Topic interface {
	Publish(ctx context.Context, data []byte) error
	Messages() <-chan TopicMsg // closed on Close
	PeerJoins() <-chan peer.ID // a peer subscribed to the topic; closed on Close
	Peers() []peer.ID          // peers currently subscribed (as far as we know)
	Close() error
}

// Node is the running network stack.
type Node struct {
	cfg    Config
	ctx    context.Context // lives until Close
	cancel context.CancelFunc

	priv crypto.PrivKey
	ds   *leveldb.Datastore
	host host.Host
	dht  *dual.DHT // nil when NoDHT
	ps   *pubsub.PubSub
	ipfs *ipfsPeer
	mdns mdns.Service // nil when NoMDNS

	direct chan DirectMsg

	bg sync.WaitGroup // background goroutines that may touch DHT/datastore

	mu       sync.Mutex
	closed   bool
	dmWG     sync.WaitGroup // in-flight DM stream handlers
	topics   map[*topic]struct{}
	closeErr error

	retries retryHub // Retry requests to running Rendezvous loops (retry.go)

	// peers is the gossipsub peer filter. It has its own lock: the filter
	// runs on the pubsub event loop, which n.mu holders (Join) wait for.
	peers *peerAllow

	changes changeHub // OnChange subscribers (status.go)
}

// New starts the node: loads or creates DataDir/identity.key (Ed25519),
// opens a persistent datastore under DataDir/ipfs, starts host, DHT,
// gossipsub (StrictSign), IPFS (bitswap), mDNS, bootstraps in the background.
func New(ctx context.Context, cfg Config) (n *Node, err error) {
	if cfg.DataDir == "" {
		return nil, errors.New("node: DataDir is required")
	}
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, fmt.Errorf("node: data dir: %w", err)
	}
	priv, err := loadOrCreateIdentity(filepath.Join(cfg.DataDir, "identity.key"))
	if err != nil {
		return nil, err
	}
	ds, err := leveldb.NewDatastore(filepath.Join(cfg.DataDir, "ipfs"), nil)
	if err != nil {
		return nil, fmt.Errorf("node: open datastore: %w", err)
	}

	// The node's own lifetime is independent of ctx (which only bounds
	// startup); everything long-lived hangs off nctx and stops on Close.
	nctx, cancel := context.WithCancel(context.Background())
	n = &Node{
		cfg:    cfg,
		ctx:    nctx,
		cancel: cancel,
		priv:   priv,
		ds:     ds,
		direct: make(chan DirectMsg, 64),
		topics: make(map[*topic]struct{}),
	}
	defer func() {
		if err != nil {
			_ = n.Close()
		}
	}()

	bootstrap := cfg.Bootstrap
	if bootstrap == nil && !cfg.NoDHT {
		bootstrap = defaultBootstrapPeers()
	}

	cm, err := connmgr.NewConnManager(100, 400, connmgr.WithGracePeriod(time.Minute))
	if err != nil {
		return nil, fmt.Errorf("node: connmgr: %w", err)
	}

	listen, err := listenAddrs(cfg.ListenPort)
	if err != nil {
		return nil, err
	}
	opts := []libp2p.Option{
		libp2p.Identity(priv),
		libp2p.ListenAddrs(listen...),
		libp2p.ConnectionManager(cm),
		libp2p.EnableRelay(),
		libp2p.EnableHolePunching(),
	}
	if !cfg.NoDHT {
		var dhtPtr atomic.Pointer[dual.DHT]
		opts = append(opts,
			libp2p.NATPortMap(),
			libp2p.EnableNATService(),
			libp2p.Routing(func(h host.Host) (routing.PeerRouting, error) {
				d, err := newDHT(h, ds, bootstrap)
				if err != nil {
					return nil, err
				}
				dhtPtr.Store(d)
				n.dht = d
				return d, nil
			}),
			libp2p.EnableAutoRelayWithPeerSource(relayPeerSource(&dhtPtr)),
		)
	}
	h, err := libp2p.New(opts...)
	if err != nil {
		return nil, fmt.Errorf("node: libp2p: %w", err)
	}
	n.host = h
	n.peers = newPeerAllow(func(p peer.ID) bool { return hasInbound(h, p) })

	n.ps, err = pubsub.NewGossipSub(nctx, h,
		pubsub.WithMessageSigning(true),
		pubsub.WithStrictSignatureVerification(true),
		pubsub.WithFloodPublish(true),
		// Own protocol id: gossipsub sends the list of subscribed topics to
		// every peer that speaks its protocol, so with the standard
		// /meshsub ids any IPFS node running pubsub would learn our topics.
		pubsub.WithGossipSubProtocols([]protocol.ID{GossipSubProtocol}, gossipSubFeatures),
		// Mesh and gossip only with peers met through the channel's
		// rendezvous, mDNS, an explicit Connect or that dialled us (peers.go).
		pubsub.WithPeerFilter(n.peers.allowed),
	)
	if err != nil {
		return nil, fmt.Errorf("node: gossipsub: %w", err)
	}

	// No content routing: nothing of ours is announced in the DHT (log
	// blocks and files live with the channel members we are connected to),
	// and provider lookups would tell DHT nodes which CIDs we want.
	n.ipfs, err = newIPFS(nctx, ds, h, nil)
	if err != nil {
		return nil, fmt.Errorf("node: ipfs: %w", err)
	}

	h.SetStreamHandler(DMProtocol, n.handleDM)
	if err := n.watchChanges(); err != nil {
		return nil, fmt.Errorf("node: event bus: %w", err)
	}

	if !cfg.NoMDNS {
		n.mdns = mdns.NewMdnsService(h, mdnsServiceName, mdnsNotifee{n})
		if err := n.mdns.Start(); err != nil {
			return nil, fmt.Errorf("node: mdns: %w", err)
		}
	}

	if n.dht != nil {
		n.bg.Add(1)
		go func() {
			defer n.bg.Done()
			n.bootstrap(bootstrap)
		}()
	}
	return n, nil
}

// bootstrap connects to the bootstrap peers in parallel (best effort) and
// then bootstraps the DHT.
func (n *Node) bootstrap(peers []peer.AddrInfo) {
	var wg sync.WaitGroup
	for _, ai := range peers {
		wg.Add(1)
		go func(ai peer.AddrInfo) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(n.ctx, 30*time.Second)
			defer cancel()
			_ = n.host.Connect(ctx, ai)
		}(ai)
	}
	wg.Wait()
	if n.ctx.Err() == nil {
		_ = n.dht.Bootstrap(n.ctx)
	}
}

func newDHT(h host.Host, ds *leveldb.Datastore, bootstrap []peer.AddrInfo) (*dual.DHT, error) {
	return dual.New(h,
		dual.DHTOption(dht.NamespacedValidator("pk", record.PublicKeyValidator{})),
		dual.DHTOption(dht.NamespacedValidator("ipns", ipns.Validator{KeyBook: h.Peerstore()})),
		dual.DHTOption(dht.Concurrency(10)),
		dual.DHTOption(dht.Mode(dht.ModeAuto)),
		dual.DHTOption(dht.Datastore(ds)),
		dual.WanDHTOption(dht.BootstrapPeers(bootstrap...)),
	)
}

// relayPeerSource feeds autorelay with candidates from the WAN DHT routing
// table; public DHT servers often run the relay v2 service.
func relayPeerSource(d *atomic.Pointer[dual.DHT]) func(ctx context.Context, num int) <-chan peer.AddrInfo {
	return func(ctx context.Context, num int) <-chan peer.AddrInfo {
		ch := make(chan peer.AddrInfo, num)
		go func() {
			defer close(ch)
			dd := d.Load()
			if dd == nil {
				return
			}
			ps := dd.WAN.Host().Peerstore()
			sent := 0
			for _, p := range dd.WAN.RoutingTable().ListPeers() {
				if sent >= num {
					return
				}
				ai := ps.PeerInfo(p)
				if len(ai.Addrs) == 0 {
					continue
				}
				select {
				case ch <- ai:
					sent++
				case <-ctx.Done():
					return
				}
			}
		}()
		return ch
	}
}

func listenAddrs(port int) ([]ma.Multiaddr, error) {
	strs := []string{
		fmt.Sprintf("/ip4/0.0.0.0/tcp/%d", port),
		fmt.Sprintf("/ip4/0.0.0.0/udp/%d/quic-v1", port),
		fmt.Sprintf("/ip6/::/tcp/%d", port),
		fmt.Sprintf("/ip6/::/udp/%d/quic-v1", port),
	}
	out := make([]ma.Multiaddr, 0, len(strs))
	for _, s := range strs {
		a, err := ma.NewMultiaddr(s)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

func loadOrCreateIdentity(path string) (crypto.PrivKey, error) {
	b, err := os.ReadFile(path)
	if err == nil {
		k, err := crypto.UnmarshalPrivateKey(b)
		if err != nil {
			return nil, fmt.Errorf("node: parse %s: %w", path, err)
		}
		return k, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("node: read identity: %w", err)
	}
	k, _, err := crypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		return nil, err
	}
	b, err = crypto.MarshalPrivateKey(k)
	if err != nil {
		return nil, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return nil, fmt.Errorf("node: write identity: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return nil, fmt.Errorf("node: write identity: %w", err)
	}
	return k, nil
}

func defaultBootstrapPeers() []peer.AddrInfo {
	peers, _ := peer.AddrInfosFromP2pAddrs(dht.DefaultBootstrapPeers...)
	return peers
}

type mdnsNotifee struct{ n *Node }

func (m mdnsNotifee) HandlePeerFound(ai peer.AddrInfo) {
	if ai.ID == m.n.host.ID() {
		return
	}
	m.n.peers.trust(ai.ID)
	go func() {
		ctx, cancel := context.WithTimeout(m.n.ctx, 15*time.Second)
		defer cancel()
		_ = m.n.host.Connect(ctx, ai)
	}()
}

func (n *Node) ID() peer.ID             { return n.host.ID() }
func (n *Node) PrivKey() crypto.PrivKey { return n.priv }

// Addrs returns full multiaddrs incl. /p2p/<id>, ordered public first, then
// private (LAN), then loopback.
func (n *Node) Addrs() []string {
	addrs := n.host.Addrs()
	rank := func(a ma.Multiaddr) int {
		switch {
		case manet.IsIPLoopback(a):
			return 2
		case manet.IsPrivateAddr(a):
			return 1
		default:
			return 0
		}
	}
	sort.SliceStable(addrs, func(i, j int) bool { return rank(addrs[i]) < rank(addrs[j]) })
	suffix := "/p2p/" + n.host.ID().String()
	out := make([]string, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, a.String()+suffix)
	}
	return out
}

func (n *Node) ConnectedPeers() []peer.ID { return n.host.Network().Peers() }

// Blocks exposes raw-block storage backed by the IPFS blockservice
// (Get fetches from the network via bitswap if the block is missing).
func (n *Node) Blocks() mlog.BlockStore { return blockStore{n} }

// AddFile chunks r into a UnixFS DAG in IPFS and returns its root CID.
// The CID is not announced in the DHT: other peers fetch the blocks over
// bitswap from the connected channel members that have them.
func (n *Node) AddFile(ctx context.Context, r io.Reader) (cid.Cid, error) {
	if err := ctx.Err(); err != nil {
		return cid.Undef, err
	}
	return n.ipfs.addFile(ctx, r)
}

// GetFile returns a reader over a UnixFS file, fetching blocks as needed.
func (n *Node) GetFile(ctx context.Context, c cid.Cid) (io.ReadCloser, error) {
	return n.ipfs.getFile(ctx, c)
}

// rendezvousCheck is how often Rendezvous re-evaluates its namespaces
// (they rotate daily).
const rendezvousCheck = time.Minute

// Rendezvous keeps advertising the DHT namespaces returned by
// namespaces(now) and looking up and connecting to other peers advertising
// them, until ctx is cancelled. Non-blocking. namespaces is called again
// every rendezvousCheck and before every lookup, so namespaces that rotate
// with time (crypto.ChannelKeys.Rendezvous) change without restarting:
// advertising stops for the ones no longer returned and starts for new ones.
// Peers found this way are allowed to mesh on gossipsub topic (see
// WithPeerFilter in New) until ctx ends.
func (n *Node) Rendezvous(ctx context.Context, topic string, namespaces func(now time.Time) []string) {
	if n.dht == nil {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return
	}
	rctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(n.ctx, cancel)
	disc := drouting.NewRoutingDiscovery(n.dht)
	n.peers.register(topic)
	kick := n.retries.add(topic, rctx.Done())

	n.bg.Add(2)
	go func() {
		defer n.bg.Done()
		n.advertiseRotating(rctx, disc, namespaces)
	}()
	go func() {
		defer n.bg.Done()
		defer stop()
		defer cancel()
		defer n.peers.unregister(topic)
		defer n.retries.remove(topic, kick)
		// Look often at first (the DHT is still warming up and the other side
		// may not have advertised yet), then settle down.
		delays := []time.Duration{3 * time.Second, 5 * time.Second, 10 * time.Second, 10 * time.Second, 15 * time.Second, 20 * time.Second}
		for i := 0; ; i++ {
			d := 30 * time.Second
			if i < len(delays) {
				d = delays[i]
			}
			var reqs []retryReq
			select {
			case <-rctx.Done():
				return
			case <-time.After(d):
			case r := <-kick.c:
				reqs = kick.drain(r) // a /retry: search now, keep the schedule
				i--
			}
			var found []peer.ID
			for _, ns := range namespaces(time.Now()) {
				found = append(found, n.findAndConnect(rctx, disc, topic, ns)...)
			}
			answerRetries(reqs, found)
		}
	}()
}

// advertiseRotating runs one advertiseLoop per namespace currently returned
// by namespaces, re-checking every rendezvousCheck.
func (n *Node) advertiseRotating(ctx context.Context, disc *drouting.RoutingDiscovery, namespaces func(time.Time) []string) {
	var wg sync.WaitGroup
	running := map[string]context.CancelFunc{}
	defer func() {
		for _, c := range running {
			c()
		}
		wg.Wait()
	}()
	for {
		reconcileLoops(running, namespaces(time.Now()), func(ns string) context.CancelFunc {
			actx, cancel := context.WithCancel(ctx)
			wg.Add(1)
			go func() {
				defer wg.Done()
				n.advertiseLoop(actx, disc, ns)
			}()
			return cancel
		})
		select {
		case <-ctx.Done():
			return
		case <-time.After(rendezvousCheck):
		}
	}
}

// reconcileLoops makes running hold exactly the namespaces in want: loops
// for namespaces no longer wanted are cancelled, missing ones are started.
func reconcileLoops(running map[string]context.CancelFunc, want []string, start func(ns string) context.CancelFunc) {
	keep := make(map[string]bool, len(want))
	for _, ns := range want {
		keep[ns] = true
	}
	for ns, cancel := range running {
		if !keep[ns] {
			cancel()
			delete(running, ns)
		}
	}
	for _, ns := range want {
		if _, ok := running[ns]; !ok {
			running[ns] = start(ns)
		}
	}
}

// advertiseLoop replaces dutil.Advertise, which waits 2 minutes after a
// failure (and the first attempt usually fails while the routing table is
// empty). We wait for the routing table, retry quickly on errors and
// re-advertise often during the first minutes so that the provider records
// pick up addresses learned later (observed public address, relay addrs).
func (n *Node) advertiseLoop(ctx context.Context, disc *drouting.RoutingDiscovery, ns string) {
	short := shortNS(ns)
	for ctx.Err() == nil && n.dht.WAN.RoutingTable().Size() == 0 && n.dht.LAN.RoutingTable().Size() == 0 {
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
	start := time.Now()
	for {
		actx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		ttl, err := disc.Advertise(actx, ns)
		cancel()
		if ctx.Err() != nil {
			return
		}
		var wait time.Duration
		switch {
		case err != nil:
			n.logf("node: advertise %s: %v", short, err)
			wait = 10 * time.Second
		case time.Since(start) < 10*time.Minute:
			n.logf("node: advertised %s (addrs: %d)", short, len(n.host.Addrs()))
			wait = time.Minute
		default:
			wait = min(7*ttl/8, 30*time.Minute)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// findAndConnect looks up the peers advertising ns, allows them on topic
// and connects to them; it returns the peers found (connected or not).
func (n *Node) findAndConnect(ctx context.Context, disc *drouting.RoutingDiscovery, topic, ns string) []peer.ID {
	fctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	peers, err := disc.FindPeers(fctx, ns)
	if err != nil {
		n.logf("node: find %s: %v", shortNS(ns), err)
		return nil
	}
	var wg sync.WaitGroup
	var found []peer.ID
	for ai := range peers {
		if ai.ID == "" || ai.ID == n.host.ID() {
			continue
		}
		found = append(found, ai.ID)
		n.peers.allow(topic, ai.ID)
		if n.host.Network().Connectedness(ai.ID) == network.Connected {
			continue
		}
		wg.Add(1)
		go func(ai peer.AddrInfo) {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			if len(ai.Addrs) == 0 {
				// Provider record without addresses: resolve them.
				found, err := n.dht.FindPeer(cctx, ai.ID)
				if err != nil {
					n.logf("node: rendezvous peer %s: no addresses: %v", ai.ID, err)
					return
				}
				ai = found
			}
			if err := n.host.Connect(cctx, ai); err != nil {
				n.logf("node: rendezvous connect %s: %v", ai.ID, err)
				return
			}
			var kinds []string
			for _, c := range n.host.Network().ConnsToPeer(ai.ID) {
				kinds = append(kinds, fmt.Sprintf("%s limited=%v", c.RemoteMultiaddr(), c.Stat().Limited))
			}
			n.logf("node: rendezvous connected to %s (%s) via %v", ai.ID, n.host.Network().Connectedness(ai.ID), kinds)
		}(ai)
	}
	wg.Wait()
	if len(found) > 0 {
		n.logf("node: find %s: %d peer(s)", shortNS(ns), len(found))
	}
	return found
}

func shortNS(ns string) string {
	if len(ns) > 24 {
		return ns[len(ns)-12:]
	}
	return ns
}

func (n *Node) logf(format string, args ...any) {
	if n.cfg.Logf != nil {
		n.cfg.Logf(format, args...)
	}
}

// Connect connects to a peer by ID (DHT lookup) or full multiaddr string.
// The peer is trusted from then on: it may mesh on every gossipsub topic
// (--connect, the inviter of a link).
func (n *Node) Connect(ctx context.Context, target string) error {
	if a, err := ma.NewMultiaddr(target); err == nil {
		ai, err := peer.AddrInfoFromP2pAddr(a)
		if err != nil {
			return fmt.Errorf("node: connect %q: %w", target, err)
		}
		if ai.ID == n.host.ID() {
			return errors.New("node: connect: cannot connect to self")
		}
		n.peers.trust(ai.ID)
		return n.host.Connect(ctx, *ai)
	}
	id, err := peer.Decode(target)
	if err != nil {
		return fmt.Errorf("node: connect: %q is neither a multiaddr nor a peer ID", target)
	}
	n.peers.trust(id)
	return n.connectID(ctx, id)
}

// connectID connects to a peer by ID without trusting it for gossipsub.
func (n *Node) connectID(ctx context.Context, id peer.ID) error {
	if id == n.host.ID() {
		return errors.New("node: connect: cannot connect to self")
	}
	if n.host.Network().Connectedness(id) == network.Connected {
		return nil
	}
	ai := n.host.Peerstore().PeerInfo(id)
	if n.dht != nil {
		if found, err := n.dht.FindPeer(ctx, id); err == nil {
			ai = found
		} else if len(ai.Addrs) == 0 {
			return fmt.Errorf("node: find peer %s: %w", id, err)
		}
	}
	if len(ai.Addrs) == 0 {
		return fmt.Errorf("node: no known addresses for %s", id)
	}
	return n.host.Connect(ctx, ai)
}

// Close shuts everything down.
func (n *Node) Close() error {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return n.closeErr
	}
	n.closed = true
	topics := make([]*topic, 0, len(n.topics))
	for t := range n.topics {
		topics = append(topics, t)
	}
	n.mu.Unlock()

	var errs []error
	for _, t := range topics {
		_ = t.Close()
	}
	if n.host != nil {
		n.host.RemoveStreamHandler(DMProtocol)
	}
	if n.mdns != nil {
		errs = append(errs, n.mdns.Close())
	}
	if n.ipfs != nil {
		errs = append(errs, n.ipfs.bserv.Close())
	}
	n.cancel()
	n.bg.Wait()
	n.dmWG.Wait()
	close(n.direct)
	if n.dht != nil {
		errs = append(errs, n.dht.Close())
	}
	if n.host != nil {
		errs = append(errs, n.host.Close())
	}
	errs = append(errs, n.ds.Close())

	n.mu.Lock()
	n.closeErr = errors.Join(errs...)
	n.mu.Unlock()
	return n.closeErr
}
