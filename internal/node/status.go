package node

import (
	"sync"

	"github.com/libp2p/go-libp2p/core/event"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
)

// Status is a snapshot of the network state for the UI.
type Status struct {
	// Peers is the number of connected meshirc peers: those that speak
	// GossipSubProtocol or DMProtocol (known after identify).
	Peers int
	// Limited counts the meshirc peers reachable only over limited
	// (relayed) connections: the chat does not flow over those.
	Limited int
	// Conns is the number of all connected libp2p peers (DHT, IPFS, ...).
	Conns int
	// DHT: the DHT runs (false with Config.NoDHT).
	DHT bool
	// DHTReady: the DHT routing table has peers (bootstrap succeeded), so
	// rendezvous lookups can work.
	DHTReady bool
}

// Status returns the current network state. Memory only (peerstore and
// routing tables), cheap enough to call on every change event.
func (n *Node) Status() Status {
	s := Status{DHT: n.dht != nil}
	if s.DHT {
		s.DHTReady = n.dht.WAN.RoutingTable().Size() > 0 || n.dht.LAN.RoutingTable().Size() > 0
	}
	ps := n.host.Network().Peers()
	s.Conns = len(ps)
	for _, p := range ps {
		if !n.isMeshirc(p) {
			continue
		}
		s.Peers++
		if n.host.Network().Connectedness(p) == network.Limited {
			s.Limited++
		}
	}
	return s
}

// isMeshirc reports whether p announced one of our protocols.
func (n *Node) isMeshirc(p peer.ID) bool {
	got, err := n.host.Peerstore().SupportsProtocols(p, GossipSubProtocol, DMProtocol)
	return err == nil && len(got) > 0
}

// Online reports whether p is connected right now (a limited, relayed
// connection counts).
func (n *Node) Online(p peer.ID) bool {
	switch n.host.Network().Connectedness(p) {
	case network.Connected, network.Limited:
		return true
	}
	return false
}

// changeHub fans "something about peers changed" out to subscribers: a
// peer connected or disconnected, finished identify, or joined or left a
// joined topic. Subscribers coalesce and debounce on their side.
type changeHub struct {
	mu   sync.Mutex
	next int
	subs map[int]func()
}

// OnChange registers f to be called (from a node goroutine, must not
// block) whenever connections or topic membership change. The returned
// function unregisters it.
func (n *Node) OnChange(f func()) (cancel func()) {
	h := &n.changes
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.subs == nil {
		h.subs = map[int]func(){}
	}
	id := h.next
	h.next++
	h.subs[id] = f
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		delete(h.subs, id)
	}
}

func (n *Node) changed() {
	h := &n.changes
	h.mu.Lock()
	subs := make([]func(), 0, len(h.subs))
	for _, f := range h.subs {
		subs = append(subs, f)
	}
	h.mu.Unlock()
	for _, f := range subs {
		f()
	}
}

// watchChanges forwards connectedness and identify events to the change
// subscribers until the node closes.
func (n *Node) watchChanges() error {
	sub, err := n.host.EventBus().Subscribe([]any{
		new(event.EvtPeerConnectednessChanged),
		new(event.EvtPeerIdentificationCompleted),
	})
	if err != nil {
		return err
	}
	n.bg.Add(1)
	go func() {
		defer n.bg.Done()
		defer sub.Close()
		for {
			select {
			case <-n.ctx.Done():
				return
			case _, ok := <-sub.Out():
				if !ok {
					return
				}
				n.changed()
			}
		}
	}()
	return nil
}
