package mlog

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/ipfs/go-cid"
)

// crashState wraps a MemState (the "persisted" state). Once armed, after
// `allow` more successful MarkKnown calls the next one either panics
// (simulating a process crash) or returns errFail (simulating a write error).
type crashState struct {
	*MemState
	mu    sync.Mutex
	armed bool
	allow int
	panic bool
}

var errFail = errors.New("injected MarkKnown failure")

type crashPanic struct{}

func (s *crashState) arm(allow int, doPanic bool) {
	s.mu.Lock()
	s.armed, s.allow, s.panic = true, allow, doPanic
	s.mu.Unlock()
}

func (s *crashState) MarkKnown(logID string, c cid.Cid, clock uint64) error {
	s.mu.Lock()
	fail := s.armed && s.allow == 0
	doPanic := s.panic
	if s.armed && s.allow > 0 {
		s.allow--
	}
	if fail {
		s.armed = false
	}
	s.mu.Unlock()
	if fail {
		if doPanic {
			panic(crashPanic{})
		}
		return errFail
	}
	return s.MemState.MarkKnown(logID, c, clock)
}

// crashed runs f and reports whether it "crashed" (panicked with crashPanic).
func crashed(t *testing.T, f func()) (didCrash bool) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(crashPanic); !ok {
				panic(r)
			}
			didCrash = true
		}
	}()
	f()
	return false
}

// crashNode is a node whose State can crash; reopen simulates a restart over
// the same block store and persisted state.
type crashNode struct {
	*node
	cs *crashState
}

func newCrashNode(t *testing.T) *crashNode {
	t.Helper()
	n := &node{bs: track(NewMemBlockStore()), st: NewMemState(), key: newKey(t)}
	cs := &crashState{MemState: n.st}
	l, err := Open(testLog, n.bs, cs, n.key)
	if err != nil {
		t.Fatal(err)
	}
	n.log = l
	return &crashNode{node: n, cs: cs}
}

func (n *crashNode) reopen(t *testing.T) {
	t.Helper()
	n.cs = &crashState{MemState: n.st}
	l, err := Open(testLog, n.bs, n.cs, n.key)
	if err != nil {
		t.Fatal(err)
	}
	n.log = l
}

func wantExactly(t *testing.T, got []*Entry, want ...*Entry) {
	t.Helper()
	assertSorted(t, got)
	if len(got) != len(want) || !sameCids(cidsOf(got), cidsOf(want)) {
		t.Fatalf("got %d entries %v, want %d %v", len(got), cidsOf(got), len(want), cidsOf(want))
	}
}

func TestCrashDuringAppendRedelivered(t *testing.T) {
	ctx := context.Background()
	n := newCrashNode(t)
	e1, _ := n.append(t, "one")
	n.cs.arm(0, true)
	if !crashed(t, func() { _, _, _ = n.log.Append(ctx, []byte("two")) }) {
		t.Fatal("expected crash")
	}
	n.reopen(t)
	heads := n.log.Heads()
	if len(heads) != 1 || heads[0].Equals(e1.CID) {
		t.Fatalf("persisted heads should point at the lost entry, got %v", heads)
	}
	got, err := n.log.Sync(ctx, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || string(got[0].Body) != "two" || !got[0].CID.Equals(heads[0]) {
		t.Fatalf("got %v", got)
	}
	wantHeads(t, n.log, heads[0])
	if again, err := n.log.Sync(ctx, nil, 0); err != nil || len(again) != 0 {
		t.Fatalf("second sync: %d entries, err %v", len(again), err)
	}
	e3, _ := n.append(t, "three")
	if !sameCids(e3.Prev, heads) || e3.Clock != 3 {
		t.Fatalf("e3 prev %v clock %d", e3.Prev, e3.Clock)
	}
}

// Append before the redelivering Sync: the pending head becomes a parent and
// must not turn into a head again once delivered.
func TestCrashThenAppendFirst(t *testing.T) {
	ctx := context.Background()
	n := newCrashNode(t)
	n.append(t, "one")
	n.cs.arm(0, true)
	crashed(t, func() { _, _, _ = n.log.Append(ctx, []byte("two")) })
	n.reopen(t)
	lost := n.log.Heads()[0]
	e3, _ := n.append(t, "three")
	if !sameCids(e3.Prev, []cid.Cid{lost}) {
		t.Fatalf("prev %v", e3.Prev)
	}
	got, err := n.log.Sync(ctx, nil, 1) // any Sync, even depth-limited
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !got[0].CID.Equals(lost) {
		t.Fatalf("got %v", cidsOf(got))
	}
	wantHeads(t, n.log, e3.CID)
}

func TestCrashDuringSyncRedelivered(t *testing.T) {
	for _, allow := range []int{0, 2, 4} {
		ctx := context.Background()
		w, es, _ := chain(t, 5)
		r := newCrashNode(t)
		r.bs.Remote = func(ctx context.Context, c cid.Cid) ([]byte, error) { return w.bs.Get(ctx, c) }
		r.cs.arm(allow, true)
		if !crashed(t, func() { _, _ = r.log.Sync(ctx, []cid.Cid{es[4].CID}, 0) }) {
			t.Fatal("expected crash")
		}
		if k := r.st.KnownCount(testLog); k != allow {
			t.Fatalf("known %d, want %d", k, allow)
		}
		r.reopen(t)
		r.bs.Remote = nil // recovery must work from local blocks only
		// Trigger: an Ingest of an unrelated new entry.
		e6, raw6 := w.append(t, "msg 6")
		got, err := r.log.Ingest(ctx, raw6, pl(raw6))
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 5-allow+1 {
			t.Fatalf("allow=%d: got %d entries", allow, len(got))
		}
		assertSorted(t, got)
		seen := map[string]bool{}
		for _, e := range got {
			seen[e.CID.String()] = true
		}
		if !seen[e6.CID.String()] {
			t.Fatal("new entry missing")
		}
		// BFS from es[4] marked the newest `allow` entries before the crash.
		for i := range 5 {
			if want := i < 5-allow; seen[es[i].CID.String()] != want {
				t.Fatalf("allow=%d: entry %d redelivered=%v, want %v", allow, i, !want, want)
			}
		}
		wantHeads(t, r.log, e6.CID)
		if r.st.KnownCount(testLog) != 6 {
			t.Fatalf("known %d", r.st.KnownCount(testLog))
		}
		if again, err := r.log.Sync(ctx, nil, 0); err != nil || len(again) != 0 {
			t.Fatalf("allow=%d: second sync: %d entries, err %v", allow, len(again), err)
		}
	}
}

// A late parent of a known entry is learned, then the crash hits: on reopen
// it is redelivered and still not a head.
func TestCrashLateParentRedelivered(t *testing.T) {
	ctx := context.Background()
	_, es, raws := chain(t, 3)
	r := newCrashNode(t)
	if _, err := r.log.Ingest(ctx, raws[2], pl(raws[2])); err == nil {
		t.Fatal("expected fetch error for missing parent")
	}
	wantHeads(t, r.log, es[2].CID)
	r.cs.arm(0, true)
	if !crashed(t, func() { _, _ = r.log.Ingest(ctx, raws[1], pl(raws[1])) }) {
		t.Fatal("expected crash")
	}
	r.reopen(t)
	got, err := r.log.Sync(ctx, nil, 0)
	if err == nil {
		t.Fatal("expected fetch error for e1 (still missing)")
	}
	wantExactly(t, got, es[1])
	wantHeads(t, r.log, es[2].CID)
	got, err = r.log.Ingest(ctx, raws[0], pl(raws[0]))
	if err != nil {
		t.Fatal(err)
	}
	wantExactly(t, got, es[0])
	wantHeads(t, r.log, es[2].CID)
}

func TestCrashRecoveryConcurrentSyncsOnce(t *testing.T) {
	ctx := context.Background()
	w, es, _ := chain(t, 10)
	r := newCrashNode(t)
	r.bs.Remote = func(ctx context.Context, c cid.Cid) ([]byte, error) { return w.bs.Get(ctx, c) }
	r.cs.arm(3, true)
	crashed(t, func() { _, _ = r.log.Sync(ctx, []cid.Cid{es[9].CID}, 0) })
	r.reopen(t)
	var wg sync.WaitGroup
	var mu sync.Mutex
	count := map[string]int{}
	for range 8 {
		wg.Go(func() {
			got, err := r.log.Sync(ctx, nil, 0)
			if err != nil {
				t.Error(err)
			}
			mu.Lock()
			for _, e := range got {
				count[e.CID.String()]++
			}
			mu.Unlock()
		})
	}
	wg.Wait()
	if len(count) != 7 {
		t.Fatalf("redelivered %d distinct entries, want 7", len(count))
	}
	for c, k := range count {
		if k != 1 {
			t.Fatalf("%s delivered %d times", c, k)
		}
	}
	wantHeads(t, r.log, es[9].CID)
}

// A MarkKnown error (no crash) leaves the rest pending; the same Log returns
// them on its next Sync, each exactly once overall.
func TestMarkKnownErrorRedeliveredInProcess(t *testing.T) {
	ctx := context.Background()
	w, es, _ := chain(t, 4)
	r := newCrashNode(t)
	r.bs.Remote = func(ctx context.Context, c cid.Cid) ([]byte, error) { return w.bs.Get(ctx, c) }
	r.cs.arm(1, false)
	got, err := r.log.Sync(ctx, []cid.Cid{es[3].CID}, 0)
	if !errors.Is(err, errFail) {
		t.Fatalf("err = %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d", len(got))
	}
	wantHeads(t, r.log, es[3].CID)
	trigger := mustGet(t, w.bs, es[0].CID)
	rest, err := r.log.Ingest(ctx, trigger, pl(trigger)) // any trigger
	if err != nil {
		t.Fatal(err)
	}
	all := append(got, rest...)
	if len(all) != 4 || !sameCids(cidsOf(all), cidsOf(es)) {
		t.Fatalf("delivered %v", cidsOf(all))
	}
	wantHeads(t, r.log, es[3].CID)

	// Same for Append.
	r.cs.arm(0, false)
	if _, _, err := r.log.Append(ctx, []byte("own")); !errors.Is(err, errFail) {
		t.Fatalf("append err = %v", err)
	}
	own := r.log.Heads()[0]
	got, err = r.log.Sync(ctx, nil, 0)
	if err != nil || len(got) != 1 || !got[0].CID.Equals(own) {
		t.Fatalf("got %v err %v", cidsOf(got), err)
	}
	wantHeads(t, r.log, own)
}

func mustGet(t *testing.T, bs *MemBlockStore, c cid.Cid) []byte {
	t.Helper()
	b, err := bs.Get(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
