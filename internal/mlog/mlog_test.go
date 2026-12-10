package mlog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipfs/go-cid"
	"github.com/libp2p/go-libp2p/core/crypto"
)

const testLog = "chan-log"

type node struct {
	log *Log
	bs  *MemBlockStore
	st  *MemState
	key crypto.PrivKey
}

func newKey(t *testing.T) crypto.PrivKey {
	t.Helper()
	k, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func newNode(t *testing.T, logID string) *node {
	t.Helper()
	n := &node{bs: track(NewMemBlockStore()), st: NewMemState(), key: newKey(t)}
	l, err := Open(logID, n.bs, n.st, n.key)
	if err != nil {
		t.Fatal(err)
	}
	n.log = l
	return n
}

func (n *node) append(t *testing.T, body string) (*Entry, []byte) {
	t.Helper()
	e, raw, err := n.log.Append(context.Background(), []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	return e, raw
}

func cidSet(cs []cid.Cid) map[string]bool {
	m := map[string]bool{}
	for _, c := range cs {
		m[c.String()] = true
	}
	return m
}

func sameCids(a, b []cid.Cid) bool {
	if len(a) != len(b) {
		return false
	}
	sa, sb := cidSet(a), cidSet(b)
	for k := range sa {
		if !sb[k] {
			return false
		}
	}
	return true
}

func wantHeads(t *testing.T, l *Log, want ...cid.Cid) {
	t.Helper()
	got := l.Heads()
	if !sameCids(got, want) {
		t.Fatalf("heads = %v, want %v", got, want)
	}
	persisted, _ := l.st.Heads(l.id)
	if !sameCids(persisted, want) {
		t.Fatalf("persisted heads = %v, want %v", persisted, want)
	}
}

func assertSorted(t *testing.T, es []*Entry) {
	t.Helper()
	if !sort.SliceIsSorted(es, func(i, j int) bool { return entryLess(es[i], es[j]) }) {
		t.Fatalf("entries not sorted by (clock, author, cid)")
	}
}

func cidsOf(es []*Entry) []cid.Cid {
	out := make([]cid.Cid, len(es))
	for i, e := range es {
		out[i] = e.CID
	}
	return out
}

// chain appends n entries to a fresh writer and returns entries and raws.
func chain(t *testing.T, n int) (*node, []*Entry, [][]byte) {
	t.Helper()
	w := newNode(t, testLog)
	var es []*Entry
	var raws [][]byte
	for i := range n {
		e, raw := w.append(t, fmt.Sprintf("msg %d", i+1))
		es = append(es, e)
		raws = append(raws, raw)
	}
	return w, es, raws
}

func TestAppendChain(t *testing.T) {
	w, es, raws := chain(t, 5)
	for i, e := range es {
		if e.Clock != uint64(i+1) {
			t.Fatalf("entry %d clock %d", i, e.Clock)
		}
		if i == 0 && len(e.Prev) != 0 {
			t.Fatalf("first entry has prev %v", e.Prev)
		}
		if i > 0 && (len(e.Prev) != 1 || !e.Prev[0].Equals(es[i-1].CID)) {
			t.Fatalf("entry %d prev %v", i, e.Prev)
		}
		d, err := Decode(raws[i])
		if err != nil {
			t.Fatal(err)
		}
		if !d.CID.Equals(e.CID) || d.Clock != e.Clock || !d.Payload.Equals(e.Payload) || d.Body != nil || !d.Payload.Equals(blockCID(e.Body)) || d.Author != e.Author || d.LogID != testLog {
			t.Fatalf("decode mismatch: %+v vs %+v", d, e)
		}
		if e.CID.Prefix().Codec != cid.Raw || e.CID.Version() != 1 {
			t.Fatalf("bad cid prefix %v", e.CID.Prefix())
		}
		if ok, _ := w.st.IsKnown(testLog, e.CID); !ok {
			t.Fatalf("appended entry not marked known")
		}
	}
	wantHeads(t, w.log, es[4].CID)

	// Reopen: heads persisted and clock continues.
	l2, err := Open(testLog, w.bs, w.st, w.key)
	if err != nil {
		t.Fatal(err)
	}
	e6, _, err := l2.Append(context.Background(), []byte("six"))
	if err != nil {
		t.Fatal(err)
	}
	if e6.Clock != 6 || !e6.Prev[0].Equals(es[4].CID) {
		t.Fatalf("after reopen: clock %d prev %v", e6.Clock, e6.Prev)
	}
}

func TestWireFormat(t *testing.T) {
	_, es, raws := chain(t, 2)
	var m map[string]any
	if err := json.Unmarshal(raws[1], &m); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(raws[1], []byte(`{"v":2,"log":"`+testLog+`","prev":["`)) {
		t.Fatalf("unexpected field order: %s", raws[1])
	}
	if m["payload"] != es[1].Payload.String() || m["epoch"] != 0.0 || len(m["drop"].([]any)) != 0 || m["author"] != es[1].Author.String() {
		t.Fatalf("unexpected wire: %s", raws[1])
	}
	if !bytes.Contains(raws[0], []byte(`"prev":[]`)) {
		t.Fatalf("empty prev must encode as []: %s", raws[0])
	}
}

func TestTwoWritersConvergeAndMerge(t *testing.T) {
	ctx := context.Background()
	a := newNode(t, testLog)
	b := newNode(t, testLog)
	e1, raw1 := a.append(t, "root")
	if got, err := b.log.Ingest(ctx, raw1, pl(raw1)); err != nil || len(got) != 1 {
		t.Fatalf("ingest root: %v %v", got, err)
	}

	// Both append concurrently from the same head.
	var wg sync.WaitGroup
	var ea, eb *Entry
	var rawA, rawB []byte
	wg.Add(2)
	go func() { defer wg.Done(); ea, rawA, _ = a.log.Append(ctx, []byte("from a")) }()
	go func() { defer wg.Done(); eb, rawB, _ = b.log.Append(ctx, []byte("from b")) }()
	wg.Wait()
	if ea == nil || eb == nil {
		t.Fatal("append failed")
	}
	for _, e := range []*Entry{ea, eb} {
		if e.Clock != 2 || len(e.Prev) != 1 || !e.Prev[0].Equals(e1.CID) {
			t.Fatalf("branch entry: clock %d prev %v", e.Clock, e.Prev)
		}
	}

	// Exchange concurrently.
	wg.Add(2)
	var gotA, gotB []*Entry
	var errA, errB error
	go func() { defer wg.Done(); gotA, errA = a.log.Ingest(ctx, rawB, pl(rawB)) }()
	go func() { defer wg.Done(); gotB, errB = b.log.Ingest(ctx, rawA, pl(rawA)) }()
	wg.Wait()
	if errA != nil || errB != nil || len(gotA) != 1 || len(gotB) != 1 {
		t.Fatalf("exchange: %v %v %v %v", gotA, errA, gotB, errB)
	}
	wantHeads(t, a.log, ea.CID, eb.CID)
	wantHeads(t, b.log, ea.CID, eb.CID)
	if a.st.KnownCount(testLog) != 3 || b.st.KnownCount(testLog) != 3 {
		t.Fatal("known sets differ")
	}

	// Merge.
	m, rawM := a.append(t, "merge")
	if len(m.Prev) != 2 || !sameCids(m.Prev, []cid.Cid{ea.CID, eb.CID}) || m.Clock != 3 {
		t.Fatalf("merge entry: clock %d prev %v", m.Clock, m.Prev)
	}
	wantHeads(t, a.log, m.CID)
	got, err := b.log.Ingest(ctx, rawM, pl(rawM))
	if err != nil || len(got) != 1 {
		t.Fatalf("ingest merge: %v %v", got, err)
	}
	wantHeads(t, b.log, m.CID)
	if n, _, _ := b.log.Append(ctx, nil); n == nil {
		t.Fatal("append after merge")
	}
}

func TestSortedOrderAcrossWriters(t *testing.T) {
	ctx := context.Background()
	writers := []*node{newNode(t, testLog), newNode(t, testLog), newNode(t, testLog)}
	_, raw0 := writers[0].append(t, "root")
	for _, w := range writers[1:] {
		if _, err := w.log.Ingest(ctx, raw0, pl(raw0)); err != nil {
			t.Fatal(err)
		}
	}
	// Each writer appends 3 entries on its own branch.
	var heads []cid.Cid
	for _, w := range writers {
		var e *Entry
		for i := range 3 {
			e, _ = w.append(t, fmt.Sprint(i))
		}
		heads = append(heads, e.CID)
	}
	r := newNode(t, testLog)
	r.bs.Remote = func(ctx context.Context, c cid.Cid) ([]byte, error) {
		for _, w := range writers {
			if ok, _ := w.bs.Has(ctx, c); ok {
				return w.bs.Get(ctx, c)
			}
		}
		return nil, ErrNotFound
	}
	got, err := r.log.Sync(ctx, heads, 0)
	if err != nil || len(got) != 10 {
		t.Fatalf("sync: %d %v", len(got), err)
	}
	assertSorted(t, got)
	wantHeads(t, r.log, heads...)
	m, _ := r.append(t, "merge")
	if m.Clock != 5 || len(m.Prev) != 3 {
		t.Fatalf("merge of 3: clock %d prev %d", m.Clock, len(m.Prev))
	}
}

func TestIngestFetchesRemoteParent(t *testing.T) {
	ctx := context.Background()
	a, es, raws := chain(t, 3)
	b := newNode(t, testLog)
	var calls atomic.Int32
	b.bs.Remote = func(ctx context.Context, c cid.Cid) ([]byte, error) {
		calls.Add(1)
		return a.bs.Get(ctx, c)
	}
	got, err := b.log.Ingest(ctx, raws[2], pl(raws[2]))
	if err != nil {
		t.Fatal(err)
	}
	if !sameCids(cidsOf(got), cidsOf(es)) || !got[0].CID.Equals(es[0].CID) {
		t.Fatalf("got %v", cidsOf(got))
	}
	assertSorted(t, got)
	if calls.Load() != 4 { // 2 entries + 2 payloads (the ingested payload came along)
		t.Fatalf("remote calls = %d, want 4", calls.Load())
	}
	wantHeads(t, b.log, es[2].CID)
}

func TestOutOfOrderIngestConverges(t *testing.T) {
	ctx := context.Background()
	// DAG: two writers branching and merging a few times.
	a := newNode(t, testLog)
	b := newNode(t, testLog)
	var all [][]byte
	var allEntries []*Entry
	add := func(e *Entry, raw []byte) { all = append(all, raw); allEntries = append(allEntries, e) }
	for round := range 3 {
		ea, ra := a.append(t, fmt.Sprint("a", round))
		eb, rb := b.append(t, fmt.Sprint("b", round))
		add(ea, ra)
		add(eb, rb)
		if _, err := a.log.Ingest(ctx, rb, pl(rb)); err != nil {
			t.Fatal(err)
		}
		if _, err := b.log.Ingest(ctx, ra, pl(ra)); err != nil {
			t.Fatal(err)
		}
	}
	m, rm := a.append(t, "final")
	add(m, rm)

	rng := rand.New(rand.NewSource(1))
	for trial := range 30 {
		r := newNode(t, testLog)
		perm := rng.Perm(len(all))
		var learned []*Entry
		for _, i := range perm {
			got, _ := r.log.Ingest(ctx, all[i], pl(all[i])) // missing parents -> error, entry kept
			learned = append(learned, got...)
			// Invariant: no head is a prev of a known entry.
			for _, h := range r.log.Heads() {
				for _, e := range allEntries {
					if ok, _ := r.st.IsKnown(testLog, e.CID); !ok {
						continue
					}
					for _, p := range e.Prev {
						if p.Equals(h) {
							t.Fatalf("trial %d: head %s is prev of known %s", trial, h, e.CID)
						}
					}
				}
			}
		}
		if len(learned) != len(all) {
			t.Fatalf("trial %d: learned %d of %d", trial, len(learned), len(all))
		}
		wantHeads(t, r.log, m.CID)
	}
}

func TestLateParentOfNonHead(t *testing.T) {
	ctx := context.Background()
	_, es, raws := chain(t, 3)
	r := newNode(t, testLog)
	if _, err := r.log.Ingest(ctx, raws[2], pl(raws[2])); err == nil {
		t.Fatal("expected fetch error for missing parent")
	}
	own, _ := r.append(t, "own") // e3 is no longer a head
	wantHeads(t, r.log, own.CID)
	got, _ := r.log.Ingest(ctx, raws[1], pl(raws[1])) // parent of e3, arrives late
	if len(got) != 1 {
		t.Fatalf("got %d", len(got))
	}
	wantHeads(t, r.log, own.CID)
	if _, err := r.log.Ingest(ctx, raws[0], pl(raws[0])); err != nil {
		t.Fatal(err)
	}
	wantHeads(t, r.log, own.CID)
	_ = es
}

func reencode(t *testing.T, raw []byte, mutate func(m map[string]any)) []byte {
	t.Helper()
	var w wireEntry
	if err := json.Unmarshal(raw, &w); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(w)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	mutate(m)
	// Rebuild in canonical field order.
	w2 := wireEntry{}
	bb, _ := json.Marshal(m)
	if err := json.Unmarshal(bb, &w2); err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(w2)
	return out
}

func TestTamperedRejected(t *testing.T) {
	ctx := context.Background()
	_, es, raws := chain(t, 2)
	other := newKey(t)

	cases := map[string][]byte{
		"payload": reencode(t, raws[1], func(m map[string]any) { m["payload"] = blockCID([]byte("tampered")).String() }),
		"epoch":   reencode(t, raws[1], func(m map[string]any) { m["epoch"] = 3 }),
		"sig": reencode(t, raws[1], func(m map[string]any) {
			s := []byte(m["sig"].(string))
			if s[0] == 'A' {
				s[0] = 'B'
			} else {
				s[0] = 'A'
			}
			m["sig"] = string(s)
		}),
		"clock": reencode(t, raws[1], func(m map[string]any) { m["clock"] = 7 }),
		"forged author": func() []byte {
			// Signed by another key but claiming the original author.
			e := *es[1]
			unsigned, _ := encode(&e, nil)
			sig, _ := other.Sign(unsigned)
			out, _ := encode(&e, sig)
			return out
		}(),
		"non-canonical": append([]byte(" "), raws[1]...),
		"version":       bytes.Replace(raws[1], []byte(`{"v":2,`), []byte(`{"v":3,`), 1),
		"garbage":       []byte("not json"),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Decode(raw); err == nil {
				t.Fatal("Decode accepted tampered entry")
			}
			r := newNode(t, testLog)
			if _, err := r.log.Ingest(ctx, raws[0], pl(raws[0])); err != nil {
				t.Fatal(err)
			}
			got, _ := r.log.Ingest(ctx, raw, pl(raw))
			if len(got) != 0 {
				t.Fatalf("ingested tampered entry")
			}
			wantHeads(t, r.log, es[0].CID)
		})
	}
}

func TestOtherLogRejected(t *testing.T) {
	ctx := context.Background()
	foreign := newNode(t, "other-log")
	_, rawF := foreign.append(t, "x")
	if _, err := Decode(rawF); err != nil {
		t.Fatalf("Decode is log-agnostic: %v", err)
	}
	r := newNode(t, testLog)
	got, _ := r.log.Ingest(ctx, rawF, pl(rawF))
	if len(got) != 0 || len(r.log.Heads()) != 0 || r.st.KnownCount(testLog) != 0 {
		t.Fatal("foreign entry accepted")
	}

	// A foreign entry in the middle of a chain is not walked through.
	w := newNode(t, testLog)
	fe, _ := foreign.append(t, "y")
	w.log.heads = []cid.Cid{fe.CID}
	w.log.clocks[fe.CID] = fe.Clock
	child, rawC := w.append(t, "child of foreign")
	var fetched []string
	r.bs.Remote = func(ctx context.Context, c cid.Cid) ([]byte, error) {
		fetched = append(fetched, c.String())
		return foreign.bs.Get(ctx, c)
	}
	got, err := r.log.Ingest(ctx, rawC, pl(rawC))
	if err != nil || len(got) != 1 || !got[0].CID.Equals(child.CID) {
		t.Fatalf("got %v %v", got, err)
	}
	if len(fetched) != 1 {
		t.Fatalf("walked through foreign entry: %v", fetched)
	}
	wantHeads(t, r.log, child.CID)
}

func TestOversizedRejected(t *testing.T) {
	ctx := context.Background()
	w := newNode(t, testLog)
	if _, _, err := w.log.Append(ctx, make([]byte, MaxEntrySize+1)); err == nil {
		t.Fatal("oversized append accepted")
	}
	if len(w.log.Heads()) != 0 {
		t.Fatal("heads changed")
	}
	big := make([]byte, MaxEntrySize+1)
	if _, err := Decode(big); err == nil {
		t.Fatal("oversized decode accepted")
	}
	if got, err := w.log.Ingest(ctx, big, pl(big)); err == nil || len(got) != 0 {
		t.Fatal("oversized ingest accepted")
	}
	// Just under the limit works.
	if _, _, err := w.log.Append(ctx, make([]byte, MaxEntrySize/2)); err != nil {
		t.Fatal(err)
	}
}

func TestMaxDepthThenFullSync(t *testing.T) {
	ctx := context.Background()
	a, es, _ := chain(t, 10)
	r := newNode(t, testLog)
	var calls atomic.Int32
	r.bs.Remote = func(ctx context.Context, c cid.Cid) ([]byte, error) {
		calls.Add(1)
		return a.bs.Get(ctx, c)
	}
	head := es[9].CID
	got, err := r.log.Sync(ctx, []cid.Cid{head}, 3)
	if err != nil {
		t.Fatal(err)
	}
	if !sameCids(cidsOf(got), cidsOf(es[7:])) || calls.Load() != 6 { // 3 entries + 3 payloads
		t.Fatalf("depth-limited sync got %d entries, %d fetches", len(got), calls.Load())
	}
	assertSorted(t, got)
	wantHeads(t, r.log, head)

	// Limited re-sync of the same head is a no-op.
	if got, err := r.log.Sync(ctx, []cid.Cid{head}, 3); err != nil || len(got) != 0 {
		t.Fatalf("re-sync: %v %v", got, err)
	}
	// Unlimited sync completes the history.
	got, err = r.log.Sync(ctx, []cid.Cid{head}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !sameCids(cidsOf(got), cidsOf(es[:7])) {
		t.Fatalf("full sync got %d entries", len(got))
	}
	assertSorted(t, got)
	wantHeads(t, r.log, head)
	if r.st.KnownCount(testLog) != 10 || calls.Load() != 20 {
		t.Fatalf("known %d fetches %d", r.st.KnownCount(testLog), calls.Load())
	}
}

func TestFetchErrorPartialAndResume(t *testing.T) {
	ctx := context.Background()
	a, es, _ := chain(t, 10)
	failOn := es[4].CID
	var failing atomic.Bool
	failing.Store(true)
	remote := func(ctx context.Context, c cid.Cid) ([]byte, error) {
		if failing.Load() && c.Equals(failOn) {
			return nil, errors.New("network down")
		}
		return a.bs.Get(ctx, c)
	}
	r := newNode(t, testLog)
	r.bs.Remote = remote
	head := es[9].CID
	got, err := r.log.Sync(ctx, []cid.Cid{head}, 0)
	if err == nil {
		t.Fatal("expected fetch error")
	}
	if !sameCids(cidsOf(got), cidsOf(es[5:])) {
		t.Fatalf("partial got %d entries", len(got))
	}
	assertSorted(t, got)
	wantHeads(t, r.log, head)
	if r.st.KnownCount(testLog) != 5 {
		t.Fatal("partial results not persisted")
	}

	// Resume after restart: a fresh Log over the same state and blocks.
	failing.Store(false)
	l2, err := Open(testLog, r.bs, r.st, r.key)
	if err != nil {
		t.Fatal(err)
	}
	got, err = l2.Sync(ctx, []cid.Cid{head}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !sameCids(cidsOf(got), cidsOf(es[:5])) {
		t.Fatalf("resume got %d entries", len(got))
	}
	wantHeads(t, l2, head)
}

func TestCtxCancelledMidWalk(t *testing.T) {
	a, es, _ := chain(t, 5)
	r := newNode(t, testLog)
	ctx, cancel := context.WithCancel(context.Background())
	var once sync.Once
	r.bs.Remote = func(fctx context.Context, c cid.Cid) ([]byte, error) {
		if c.Equals(es[2].CID) {
			fired := false
			once.Do(func() { cancel(); fired = true })
			if fired {
				return nil, fctx.Err()
			}
		}
		return a.bs.Get(fctx, c)
	}
	// The context ends during the walk: payloads are fetched only after it,
	// so nothing is learned, but the fetched skeletons stay stored.
	got, err := r.log.Sync(ctx, []cid.Cid{es[4].CID}, 0)
	if !errors.Is(err, context.Canceled) || len(got) != 0 {
		t.Fatalf("got %d, err %v", len(got), err)
	}
	for _, e := range es[3:] {
		if ok, _ := r.bs.Has(context.Background(), e.CID); !ok {
			t.Fatalf("skeleton %s not kept", e.CID)
		}
	}
	got, err = r.log.Sync(context.Background(), []cid.Cid{es[4].CID}, 0)
	if err != nil || len(got) != 5 {
		t.Fatalf("retry got %d, err %v", len(got), err)
	}
	wantHeads(t, r.log, es[4].CID)
}

func TestResyncKnownIsNoop(t *testing.T) {
	ctx := context.Background()
	a, es, _ := chain(t, 4)
	r := newNode(t, testLog)
	var calls atomic.Int32
	r.bs.Remote = func(ctx context.Context, c cid.Cid) ([]byte, error) {
		calls.Add(1)
		return a.bs.Get(ctx, c)
	}
	if _, err := r.log.Sync(ctx, []cid.Cid{es[3].CID}, 0); err != nil {
		t.Fatal(err)
	}
	before := calls.Load()
	for range 3 {
		got, err := r.log.Sync(ctx, []cid.Cid{es[3].CID, es[1].CID}, 0)
		if err != nil || len(got) != 0 {
			t.Fatalf("re-sync: %v %v", got, err)
		}
	}
	if calls.Load() != before {
		t.Fatal("re-sync fetched blocks")
	}
	wantHeads(t, r.log, es[3].CID)
	// Writer syncing its own heads is a no-op too.
	if got, err := a.log.Sync(ctx, a.log.Heads(), 0); err != nil || len(got) != 0 {
		t.Fatalf("self sync: %v %v", got, err)
	}
}

func TestAppendNotBlockedBySlowSync(t *testing.T) {
	a, es, _ := chain(t, 3)
	r := newNode(t, testLog)
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	r.bs.Remote = func(ctx context.Context, c cid.Cid) ([]byte, error) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		return a.bs.Get(ctx, c)
	}
	done := make(chan error)
	go func() {
		_, err := r.log.Sync(context.Background(), []cid.Cid{es[2].CID}, 0)
		done <- err
	}()
	<-entered
	appended := make(chan *Entry)
	go func() {
		e, _, _ := r.log.Append(context.Background(), []byte("local"))
		appended <- e
	}()
	var own *Entry
	select {
	case own = <-appended:
	case <-time.After(5 * time.Second):
		t.Fatal("Append blocked by Sync")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	wantHeads(t, r.log, own.CID, es[2].CID)
	m, _ := r.append(t, "merge")
	if m.Clock != 4 || len(m.Prev) != 2 {
		t.Fatalf("merge: clock %d prev %d", m.Clock, len(m.Prev))
	}
}

func TestConcurrentSyncsSameData(t *testing.T) {
	a, es, _ := chain(t, 20)
	r := newNode(t, testLog)
	r.bs.Remote = func(ctx context.Context, c cid.Cid) ([]byte, error) { return a.bs.Get(ctx, c) }
	var wg sync.WaitGroup
	var mu sync.Mutex
	total := 0
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := r.log.Sync(context.Background(), []cid.Cid{es[19-i].CID}, 0)
			if err != nil {
				t.Error(err)
			}
			mu.Lock()
			total += len(got)
			mu.Unlock()
		}()
	}
	wg.Wait()
	if total != 20 {
		t.Fatalf("entries delivered %d times in total, want exactly 20", total)
	}
	wantHeads(t, r.log, es[19].CID)
}

// Writers' block stores, so pl can hand a receiver an entry's payload along
// with its block, like chat does.
var (
	storesMu sync.Mutex
	stores   []*MemBlockStore
)

func track(bs *MemBlockStore) *MemBlockStore {
	storesMu.Lock()
	defer storesMu.Unlock()
	stores = append(stores, bs)
	return bs
}

// pl returns the payload of the entry block raw from any tracked store
// (nil if raw is not an entry with a payload or nobody has it).
func pl(raw []byte) []byte {
	e, err := Decode(raw)
	if err != nil || !e.Payload.Defined() {
		return nil
	}
	storesMu.Lock()
	defer storesMu.Unlock()
	for _, bs := range stores {
		if ok, _ := bs.Has(context.Background(), e.Payload); ok {
			b, _ := bs.Get(context.Background(), e.Payload)
			return b
		}
	}
	return nil
}
