package node

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"

	"github.com/thegriglat/meshirc/internal/crypto"
)

func TestPeerAllow(t *testing.T) {
	in := map[peer.ID]bool{}
	a := newPeerAllow(func(p peer.ID) bool { return in[p] })
	p1, p2, p3 := peer.ID("p1"), peer.ID("p2"), peer.ID("p3")

	if a.allowed(p1, "t1") {
		t.Fatal("unknown peer allowed")
	}
	// Found outside a running rendezvous: ignored.
	a.allow("t1", p1)
	if a.allowed(p1, "t1") {
		t.Fatal("allowed without a rendezvous for the topic")
	}

	a.register("t1")
	a.allow("t1", p1)
	if !a.allowed(p1, "t1") {
		t.Fatal("rendezvous peer not allowed on its topic")
	}
	if a.allowed(p1, "t2") {
		t.Fatal("rendezvous peer leaked to another topic")
	}

	a.trust(p2)
	if !a.allowed(p2, "t1") || !a.allowed(p2, "anything") {
		t.Fatal("trusted peer not allowed everywhere")
	}

	// Two rendezvous for one topic: the set lives until the last ends.
	a.register("t1")
	a.unregister("t1")
	if !a.allowed(p1, "t1") {
		t.Fatal("set dropped while a rendezvous still runs")
	}
	a.unregister("t1")
	if a.allowed(p1, "t1") {
		t.Fatal("set kept after the rendezvous ended")
	}
	if !a.allowed(p2, "t1") {
		t.Fatal("trust is not per rendezvous")
	}
	if a.allowed(p3, "t1") {
		t.Fatal("stranger allowed")
	}
	in[p3] = true
	if !a.allowed(p3, "t1") {
		t.Fatal("peer that dialled us not allowed")
	}
}

func TestReconcileLoopsRotation(t *testing.T) {
	k := crypto.DeriveChannelKeys("#c", "secret")
	running := map[string]context.CancelFunc{}
	started := map[string]int{}
	cancelled := map[string]int{}
	start := func(ns string) context.CancelFunc {
		started[ns]++
		return func() { cancelled[ns]++ }
	}

	day1 := time.Date(2025, 12, 10, 23, 59, 0, 0, time.UTC)
	reconcileLoops(running, k.Rendezvous(day1), start)
	reconcileLoops(running, k.Rendezvous(day1.Add(30*time.Second)), start) // same day: no change
	today, yesterday := k.RendezvousDay(20432), k.RendezvousDay(20431)
	if len(running) != 2 || started[today] != 1 || started[yesterday] != 1 || len(cancelled) != 0 {
		t.Fatalf("day 1: running=%v started=%v cancelled=%v", keys(running), started, cancelled)
	}

	// Midnight passes while the channel is open: the day before yesterday
	// stops, the new day starts, the old current day keeps running.
	reconcileLoops(running, k.Rendezvous(day1.Add(2*time.Minute)), start)
	tomorrow := k.RendezvousDay(20433)
	if got := keys(running); !slices.Equal(got, sorted(tomorrow, today)) {
		t.Fatalf("after midnight running = %v", got)
	}
	if cancelled[yesterday] != 1 || started[today] != 1 || started[tomorrow] != 1 {
		t.Fatalf("after midnight started=%v cancelled=%v", started, cancelled)
	}

	reconcileLoops(running, nil, start)
	if len(running) != 0 || cancelled[today] != 1 || cancelled[tomorrow] != 1 {
		t.Fatalf("stop all: running=%v cancelled=%v", keys(running), cancelled)
	}
}

func keys(m map[string]context.CancelFunc) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func sorted(s ...string) []string { slices.Sort(s); return s }

func TestFilterConnectDirections(t *testing.T) {
	a, b := pair(t) // b.Connect(a)
	if !b.peers.allowed(a.ID(), "any") {
		t.Fatal("Connect did not trust the peer")
	}
	if !a.peers.allowed(b.ID(), "any") {
		t.Fatal("peer that dialled us not allowed")
	}
	// A dials C only to send a DM: C must not be allowed at A (C allows A,
	// which dialled it).
	c := newTestNode(t, "")
	a.host.Peerstore().AddAddrs(c.ID(), c.host.Addrs(), time.Hour)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := a.SendDirect(ctx, c.ID(), []byte("x")); err != nil {
		t.Fatal(err)
	}
	if a.peers.allowed(c.ID(), "any") {
		t.Fatal("DM dial made the peer allowed")
	}
	if !c.peers.allowed(a.ID(), "any") {
		t.Fatal("DM sender that dialled us not allowed")
	}
}

func TestOwnGossipSubProtocol(t *testing.T) {
	n := newTestNode(t, "")
	var ours bool
	for _, p := range n.host.Mux().Protocols() {
		if strings.HasPrefix(string(p), "/meshsub/") || p == protocol.ID("/floodsub/1.0.0") {
			t.Fatalf("speaks standard pubsub protocol %s: IPFS nodes would see our topics", p)
		}
		ours = ours || p == GossipSubProtocol
	}
	if !ours {
		t.Fatalf("%s not registered", GossipSubProtocol)
	}
}

// TestHubRelays: A and C both --connect to B (no DHT). B never dialled
// anyone, yet it must relay A's messages to C over the gossipsub mesh.
func TestHubRelays(t *testing.T) {
	b := newTestNode(t, "")
	a := newTestNode(t, "")
	c := newTestNode(t, "")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, n := range []*Node{a, c} {
		if err := n.Connect(ctx, b.Addrs()[0]); err != nil {
			t.Fatal(err)
		}
	}
	const topicName = "hub-test"
	join := func(n *Node) Topic {
		tp, err := n.Join(topicName)
		if err != nil {
			t.Fatal(err)
		}
		return tp
	}
	ta, _, tc := join(a), join(b), join(c)
	if contains(a.ConnectedPeers(), c.ID()) {
		t.Fatal("A and C must only be connected through B")
	}
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for i := 0; ; i++ {
		select {
		case m := <-tc.Messages():
			if m.From != a.ID() {
				t.Fatalf("From = %s", m.From)
			}
			return
		case <-tick.C:
			_ = ta.Publish(ctx, []byte{byte(i)})
		case <-ctx.Done():
			t.Fatal("C never got A's message through B")
		}
	}
}
