package node

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

func TestPing(t *testing.T) {
	a, b := pair(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	res, err := b.Ping(ctx, a.ID(), false)
	if err != nil {
		t.Fatalf("Ping: %v", err)
	}
	if res.RTT <= 0 || res.Relayed {
		t.Fatalf("Ping result %+v", res)
	}

	// No connection and no way to find the peer: ErrNotConnected, with or
	// without a connection attempt.
	c := newTestNode(t, "")
	if _, err := c.Ping(ctx, a.ID(), false); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("Ping without connection: %v", err)
	}
	start := time.Now()
	if _, err := c.Ping(ctx, a.ID(), true); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("Ping with connect to an unknown peer: %v", err)
	}
	if d := time.Since(start); d > PingConnectTimeout+5*time.Second {
		t.Fatalf("connect attempt took %v", d)
	}
}

// newDHTNode starts a node with the DHT but no public bootstrap peers.
func newDHTNode(t *testing.T) *Node {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	n, err := New(ctx, Config{DataDir: t.TempDir(), NoMDNS: true, Bootstrap: []peer.AddrInfo{},
		Logf: func(f string, a ...any) { t.Logf(f, a...) }})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = n.Close() })
	return n
}

func TestRetry(t *testing.T) {
	hub, a, b := newDHTNode(t), newDHTNode(t), newDHTNode(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	for _, n := range []*Node{a, b} {
		if err := n.Connect(ctx, hub.Addrs()[len(hub.Addrs())-1]); err != nil {
			t.Fatalf("connect to hub: %v", err)
		}
	}
	ns := func(time.Time) []string { return []string{"meshirc-test-retry"} }

	if _, err := b.Retry(ctx, "topic"); !errors.Is(err, errNoRendezvous) {
		t.Fatalf("Retry without rendezvous: %v", err)
	}

	actx, acancel := context.WithCancel(ctx)
	defer acancel()
	a.Rendezvous(actx, "topic", ns)
	bctx, bcancel := context.WithCancel(ctx)
	b.Rendezvous(bctx, "topic", ns)

	// Concurrent retries share the lookup; repeat until A has advertised.
	var found []peer.ID
	for found == nil || !contains(found, a.ID()) {
		if ctx.Err() != nil {
			t.Fatal("B never found A")
		}
		var wg sync.WaitGroup
		results := make([][]peer.ID, 3)
		errs := make([]error, 3)
		for i := range results {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				results[i], errs[i] = b.Retry(ctx, "topic")
			}(i)
		}
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("Retry %d: %v", i, err)
			}
		}
		found = results[0]
		if found == nil {
			found = []peer.ID{}
		}
		time.Sleep(300 * time.Millisecond)
	}
	if contains(found, b.ID()) {
		t.Fatal("Retry returned self")
	}
	if !contains(b.ConnectedPeers(), a.ID()) {
		t.Fatal("B not connected to A after Retry")
	}

	// Stopping the rendezvous unregisters its loop; Retry fails fast.
	bcancel()
	deadline := time.Now().Add(10 * time.Second)
	for b.retries.slots() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("retry slots left: %d", b.retries.slots())
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := b.Retry(ctx, "topic"); !errors.Is(err, errNoRendezvous) {
		t.Fatalf("Retry after stop: %v", err)
	}

	// Without the DHT Retry says so.
	if _, err := newTestNode(t, "").Retry(ctx, "topic"); !errors.Is(err, ErrNoDHT) {
		t.Fatalf("Retry without DHT: %v", err)
	}
}
