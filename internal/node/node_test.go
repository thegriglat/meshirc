package node

import (
	"bytes"
	"context"
	"crypto/rand"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

func newTestNode(t *testing.T, dir string) *Node {
	t.Helper()
	if dir == "" {
		dir = t.TempDir()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	n, err := New(ctx, Config{DataDir: dir, NoDHT: true, NoMDNS: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = n.Close() })
	return n
}

// pair returns two nodes with B connected to A.
func pair(t *testing.T) (a, b *Node) {
	t.Helper()
	a = newTestNode(t, "")
	b = newTestNode(t, "")
	addrs := a.Addrs()
	if len(addrs) == 0 {
		t.Fatal("A has no addresses")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := b.Connect(ctx, addrs[0]); err != nil {
		t.Fatalf("Connect %s: %v", addrs[0], err)
	}
	if !contains(b.ConnectedPeers(), a.ID()) {
		t.Fatal("B not connected to A")
	}
	return a, b
}

func contains(ps []peer.ID, p peer.ID) bool {
	for _, x := range ps {
		if x == p {
			return true
		}
	}
	return false
}

func TestIdentityPersists(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	n1, err := New(ctx, Config{DataDir: dir, NoDHT: true, NoMDNS: true})
	if err != nil {
		t.Fatal(err)
	}
	id := n1.ID()
	if fi, err := os.Stat(filepath.Join(dir, "identity.key")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("identity.key: %v %v", fi, err)
	}
	pub, err := id.ExtractPublicKey()
	if err != nil {
		t.Fatal(err)
	}
	if !n1.PrivKey().GetPublic().Equals(pub) {
		t.Fatal("PrivKey does not match ID")
	}
	if err := n1.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	n2, err := New(ctx, Config{DataDir: dir, NoDHT: true, NoMDNS: true})
	if err != nil {
		t.Fatal(err)
	}
	defer n2.Close()
	if n2.ID() != id {
		t.Fatalf("ID changed across restart: %s != %s", n2.ID(), id)
	}
}

func TestCloseIdempotent(t *testing.T) {
	n := newTestNode(t, "")
	tp, err := n.Join("x")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if err := n.Close(); err != nil {
			t.Fatalf("Close #%d: %v", i, err)
		}
	}
	if err := tp.Close(); err != nil {
		t.Fatalf("topic Close after node Close: %v", err)
	}
	if _, ok := <-tp.Messages(); ok {
		t.Fatal("Messages not closed")
	}
	if _, ok := <-n.Direct(); ok {
		t.Fatal("Direct not closed")
	}
	if _, err := n.Join("y"); err == nil {
		t.Fatal("Join after Close succeeded")
	}
}

func TestPubSub(t *testing.T) {
	a, b := pair(t)
	ta, err := a.Join("meshirc-test")
	if err != nil {
		t.Fatal(err)
	}
	tb, err := b.Join("meshirc-test")
	if err != nil {
		t.Fatal(err)
	}

	waitJoin := func(tp Topic, want peer.ID) {
		t.Helper()
		timeout := time.After(20 * time.Second)
		for {
			select {
			case p := <-tp.PeerJoins():
				if p == want {
					return
				}
			case <-timeout:
				t.Fatalf("no PeerJoin for %s", want)
			}
		}
	}
	waitJoin(ta, b.ID())
	waitJoin(tb, a.ID())
	if !contains(ta.Peers(), b.ID()) {
		t.Fatalf("A.Peers() = %v, want %s", ta.Peers(), b.ID())
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	payload := []byte("hello from A")
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	if err := ta.Publish(ctx, payload); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case m := <-tb.Messages():
			if m.From != a.ID() {
				t.Fatalf("From = %s, want %s", m.From, a.ID())
			}
			if !bytes.Equal(m.Data, payload) {
				t.Fatalf("Data = %q", m.Data)
			}
			// Own messages must be filtered out on A.
			select {
			case m := <-ta.Messages():
				t.Fatalf("A received own message %q", m.Data)
			case <-time.After(500 * time.Millisecond):
			}
			if err := tb.Close(); err != nil {
				t.Fatalf("topic Close: %v", err)
			}
			if err := tb.Close(); err != nil {
				t.Fatalf("topic Close twice: %v", err)
			}
			return
		case <-tick.C:
			_ = ta.Publish(ctx, payload)
		case <-ctx.Done():
			t.Fatal("B did not receive message")
		}
	}
}

func TestBlocksBitswap(t *testing.T) {
	a, b := pair(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	data := []byte("a raw block of meshirc log data")
	c, err := a.Blocks().Put(ctx, data)
	if err != nil {
		t.Fatal(err)
	}
	if c.Version() != 1 || c.Type() != 0x55 {
		t.Fatalf("unexpected CID %s", c)
	}
	if ok, err := a.Blocks().Has(ctx, c); err != nil || !ok {
		t.Fatalf("A.Has = %v, %v", ok, err)
	}
	if ok, err := b.Blocks().Has(ctx, c); err != nil || ok {
		t.Fatalf("B.Has before fetch = %v, %v", ok, err)
	}
	got, err := b.Blocks().Get(ctx, c)
	if err != nil {
		t.Fatalf("B.Get: %v", err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("got %q", got)
	}
	if ok, err := b.Blocks().Has(ctx, c); err != nil || !ok {
		t.Fatalf("B.Has after fetch = %v, %v", ok, err)
	}
}

func TestFileTransfer(t *testing.T) {
	a, b := pair(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	data := make([]byte, 1<<20)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	c, err := a.AddFile(ctx, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if c.Version() != 1 {
		t.Fatalf("want CIDv1, got %s", c)
	}
	r, err := b.GetFile(ctx, c)
	if err != nil {
		t.Fatalf("GetFile: %v", err)
	}
	defer r.Close()
	got, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("file mismatch: got %d bytes", len(got))
	}
}

func TestDirect(t *testing.T) {
	a, b := pair(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	recv := func(n *Node, from peer.ID, want []byte) {
		t.Helper()
		select {
		case m := <-n.Direct():
			if m.From != from || !bytes.Equal(m.Data, want) {
				t.Fatalf("got %s %q, want %s %q", m.From, m.Data, from, want)
			}
		case <-ctx.Done():
			t.Fatal("no direct message")
		}
	}

	if err := b.SendDirect(ctx, a.ID(), []byte("hi A")); err != nil {
		t.Fatal(err)
	}
	recv(a, b.ID(), []byte("hi A"))
	if err := a.SendDirect(ctx, b.ID(), []byte("hi B")); err != nil {
		t.Fatal(err)
	}
	recv(b, a.ID(), []byte("hi B"))

	big := make([]byte, MaxDirectSize)
	if err := a.SendDirect(ctx, b.ID(), big); err != nil {
		t.Fatalf("max-size message: %v", err)
	}
	recv(b, a.ID(), big)
	if err := a.SendDirect(ctx, b.ID(), make([]byte, MaxDirectSize+1)); err == nil {
		t.Fatal("oversized message accepted")
	}
}

func TestConnectByID(t *testing.T) {
	a, b := pair(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Already connected: by-ID connect is a no-op success.
	if err := b.Connect(ctx, a.ID().String()); err != nil {
		t.Fatal(err)
	}
	if err := b.Connect(ctx, "not a peer"); err == nil {
		t.Fatal("garbage target accepted")
	}
	// Rendezvous without DHT is a no-op and must not block or panic.
	b.Rendezvous(ctx, "topic", func(time.Time) []string { return []string{"ns"} })
}
