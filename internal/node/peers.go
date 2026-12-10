package node

import (
	"sync"

	pubsub "github.com/libp2p/go-libp2p-pubsub"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
)

// GossipSubProtocol is the gossipsub protocol id meshirc nodes speak
// (gossipsub v1.2 under an own name, see New).
const GossipSubProtocol = protocol.ID("/meshirc/meshsub/1.2.0")

// gossipSubFeatures enables the gossipsub v1.2 features (mesh, peer
// exchange, IDONTWANT) for GossipSubProtocol.
func gossipSubFeatures(feat pubsub.GossipSubFeature, proto protocol.ID) bool {
	if proto != GossipSubProtocol {
		return false
	}
	switch feat {
	case pubsub.GossipSubFeatureMesh, pubsub.GossipSubFeaturePX, pubsub.GossipSubFeatureIdontwant:
		return true
	}
	return false
}

// peerAllow decides which peers gossipsub may use for a topic (mesh,
// gossip, IWANT replies). Allowed are:
//   - trusted peers (mDNS, explicit Connect: --connect, the inviter) on
//     every topic;
//   - peers found at the topic's rendezvous, on that topic only;
//   - peers that dialled us (inbound connection): they found us through
//     one of the above on their side, and without this the trust would be
//     one-sided: a node that others --connect to (with --no-dht) would
//     never put them in its mesh and so never relay between them. Random
//     IPFS nodes dialling us for the DHT do not speak GossipSubProtocol, so
//     they never reach the filter.
//
// Not allowed: peers we dialled for other reasons (DHT, another channel's
// rendezvous, a DM).
//
// What the filter does not cover: gossipsub still tells every peer that
// speaks GossipSubProtocol which topics we are subscribed to, and our own
// messages are flood-published to every peer that announced the topic
// (it already knows the topic then).
type peerAllow struct {
	inbound func(peer.ID) bool // nil = none

	mu      sync.RWMutex
	trusted map[peer.ID]struct{}
	// topics[topic] is nil until a Rendezvous for the topic runs; regs
	// counts the running ones so that the set survives until the last ends.
	topics map[string]map[peer.ID]struct{}
	regs   map[string]int
}

func newPeerAllow(inbound func(peer.ID) bool) *peerAllow {
	return &peerAllow{
		inbound: inbound,
		trusted: map[peer.ID]struct{}{},
		topics:  map[string]map[peer.ID]struct{}{},
		regs:    map[string]int{},
	}
}

// allowed is the pubsub.PeerFilter. It runs on the pubsub event loop and
// must not call into pubsub.
func (a *peerAllow) allowed(p peer.ID, topic string) bool {
	a.mu.RLock()
	_, ok := a.trusted[p]
	if !ok {
		_, ok = a.topics[topic][p]
	}
	a.mu.RUnlock()
	return ok || (a.inbound != nil && a.inbound(p))
}

// hasInbound reports whether p has an inbound connection on h's network.
func hasInbound(h host.Host, p peer.ID) bool {
	for _, c := range h.Network().ConnsToPeer(p) {
		if c.Stat().Direction == network.DirInbound {
			return true
		}
	}
	return false
}

// trust allows p on every topic.
func (a *peerAllow) trust(p peer.ID) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.trusted[p] = struct{}{}
}

// register starts tracking peers found for topic (one call per running
// Rendezvous, paired with unregister).
func (a *peerAllow) register(topic string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.regs[topic]++
	if a.topics[topic] == nil {
		a.topics[topic] = map[peer.ID]struct{}{}
	}
}

// unregister forgets the peers found for topic once no rendezvous for it
// runs any more.
func (a *peerAllow) unregister(topic string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.regs[topic]--
	if a.regs[topic] <= 0 {
		delete(a.regs, topic)
		delete(a.topics, topic)
	}
}

// allow allows p on topic if a rendezvous for topic is running.
func (a *peerAllow) allow(topic string, p peer.ID) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if set := a.topics[topic]; set != nil {
		set[p] = struct{}{}
	}
}
