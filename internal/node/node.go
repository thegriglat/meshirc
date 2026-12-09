// Package node wraps everything network-related into one object: a libp2p
// host (persistent identity, NAT traversal, relay, hole punching), a dual
// Kademlia DHT on the public IPFS network, mDNS for the LAN, gossipsub, an
// embedded IPFS peer (ipfs-lite, persistent datastore) and a direct-message
// stream protocol.
package node

import (
	"context"
	"io"

	"github.com/ipfs/go-cid"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/thegriglat/meshirc/internal/mlog"
)

// DMProtocol is the libp2p protocol id for direct messages.
const DMProtocol = "/meshirc/dm/1.0.0"

// Config configures a Node.
type Config struct {
	DataDir    string          // identity.key, ipfs datastore live here
	ListenPort int             // TCP+QUIC port; 0 = random
	Bootstrap  []peer.AddrInfo // nil = ipfs-lite DefaultBootstrapPeers()
	NoMDNS     bool
	NoDHT      bool // tests: no public network at all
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
	// TODO: fields
}

// New starts the node: loads or creates DataDir/identity.key (Ed25519),
// opens a persistent datastore under DataDir/ipfs, starts host, DHT,
// gossipsub (StrictSign), ipfs-lite, mDNS, bootstraps in the background.
func New(ctx context.Context, cfg Config) (*Node, error) {
	panic("TODO")
}

func (n *Node) ID() peer.ID               { panic("TODO") }
func (n *Node) PrivKey() crypto.PrivKey   { panic("TODO") }
func (n *Node) Addrs() []string           { panic("TODO") } // full multiaddrs incl. /p2p/<id>
func (n *Node) ConnectedPeers() []peer.ID { panic("TODO") }

// Blocks exposes raw-block storage backed by the ipfs-lite blockservice
// (Get fetches from the network via bitswap if the block is missing).
func (n *Node) Blocks() mlog.BlockStore { panic("TODO") }

// AddFile chunks r into a UnixFS DAG in IPFS and returns its root CID.
func (n *Node) AddFile(ctx context.Context, r io.Reader) (cid.Cid, error) { panic("TODO") }

// GetFile returns a reader over a UnixFS file, fetching blocks as needed.
func (n *Node) GetFile(ctx context.Context, c cid.Cid) (io.ReadCloser, error) { panic("TODO") }

// Join subscribes to a gossipsub topic.
func (n *Node) Join(topic string) (Topic, error) { panic("TODO") }

// Rendezvous advertises ns in the DHT and keeps looking up and connecting to
// other peers advertising it, until ctx is cancelled. Non-blocking.
func (n *Node) Rendezvous(ctx context.Context, ns string) { panic("TODO") }

// Connect connects to a peer by ID (DHT lookup) or full multiaddr string.
func (n *Node) Connect(ctx context.Context, target string) error { panic("TODO") }

// SendDirect opens a DMProtocol stream to p (connecting first if needed) and
// writes one length-prefixed message (max 64 KiB).
func (n *Node) SendDirect(ctx context.Context, p peer.ID, data []byte) error { panic("TODO") }

// Direct returns incoming direct messages.
func (n *Node) Direct() <-chan DirectMsg { panic("TODO") }

// Close shuts everything down.
func (n *Node) Close() error { panic("TODO") }
