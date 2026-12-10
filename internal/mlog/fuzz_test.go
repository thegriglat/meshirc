package mlog

import (
	"bytes"
	"context"
	"fmt"
	"math/rand"
	"sort"
	"sync"
	"testing"

	"github.com/ipfs/go-cid"
	"github.com/libp2p/go-libp2p/core/crypto"
)

// fuzzKey returns a deterministic Ed25519 key, so fixtures (and the seed
// corpus derived from them) are identical across runs.
func fuzzKey(tb testing.TB, seed int64) crypto.PrivKey {
	tb.Helper()
	k, _, err := crypto.GenerateEd25519Key(rand.New(rand.NewSource(seed)))
	if err != nil {
		tb.Fatal(err)
	}
	return k
}

// fuzzDAG is a fixed multi-writer DAG used by FuzzIngestOrder.
type fuzzDAG struct {
	entries        []*Entry // creation order (topological)
	raws           [][]byte
	foreign        []byte  // valid entry of another log
	droppedPayload cid.Cid // payload retracted by the tombstone
	heads          []cid.Cid
	order          []string // CIDs sorted by entryLess
}

var (
	fuzzDAGOnce sync.Once
	fuzzDAGVal  *fuzzDAG
	fuzzDAGErr  error
)

// buildFuzzDAG: three writers branch from a common root, exchange some of
// their entries (creating merges), and end with two concurrent heads.
func buildFuzzDAG(tb testing.TB) *fuzzDAG {
	tb.Helper()
	fuzzDAGOnce.Do(func() { fuzzDAGVal, fuzzDAGErr = makeFuzzDAG(tb) })
	if fuzzDAGErr != nil {
		tb.Fatal(fuzzDAGErr)
	}
	return fuzzDAGVal
}

func makeFuzzDAG(tb testing.TB) (*fuzzDAG, error) {
	ctx := context.Background()
	d := &fuzzDAG{}
	var ws []*Log
	for i := range 3 {
		l, err := Open(testLog, track(NewMemBlockStore()), NewMemState(), fuzzKey(tb, int64(i+1)))
		if err != nil {
			return nil, err
		}
		ws = append(ws, l)
	}
	appendTo := func(w int, body string) error {
		e, raw, err := ws[w].Append(ctx, []byte(body))
		if err != nil {
			return err
		}
		d.entries = append(d.entries, e)
		d.raws = append(d.raws, raw)
		return nil
	}
	// dropOwn makes writer w retract its entry with the given body.
	dropOwn := func(w int, body string) error {
		for _, e := range d.entries {
			if string(e.Body) == body {
				d.droppedPayload = e.Payload
				t, raw, err := ws[w].AppendDraft(ctx, Draft{Drop: []cid.Cid{e.CID}})
				if err != nil {
					return err
				}
				d.entries = append(d.entries, t)
				d.raws = append(d.raws, raw)
				return nil
			}
		}
		return fmt.Errorf("no entry %q", body)
	}
	// deliver gives writer w every entry created so far (in order).
	deliver := func(w int) error {
		for _, raw := range d.raws {
			if _, err := ws[w].Ingest(ctx, raw, pl(raw)); err != nil {
				return err
			}
		}
		return nil
	}
	steps := []func() error{
		func() error { return appendTo(0, "root") },
		func() error { return deliver(1) },
		func() error { return deliver(2) },
		func() error { return appendTo(0, "a1") },
		func() error { return appendTo(1, "b1") },
		func() error { return appendTo(2, "c1") },
		func() error { return appendTo(1, "b2") },
		func() error { return deliver(0) }, // a merges b and c
		func() error { return appendTo(0, "a2 merge") },
		func() error { return appendTo(2, "c2") },
		func() error { return appendTo(2, "c3") },
		func() error { return deliver(1) },
		func() error { return appendTo(1, "b3 merge") },
		func() error { return appendTo(0, "a3") },
		func() error { return appendTo(2, "") },  // empty body
		func() error { return dropOwn(1, "b1") }, // tombstone, not delivered to the writers
	}
	for _, s := range steps {
		if err := s(); err != nil {
			return nil, err
		}
	}
	// Reference: one node ingesting everything in creation order.
	ref, err := Open(testLog, NewMemBlockStore(), NewMemState(), fuzzKey(tb, 100))
	if err != nil {
		return nil, err
	}
	var all []*Entry
	for _, raw := range d.raws {
		got, err := ref.Ingest(ctx, raw, pl(raw))
		if err != nil {
			return nil, err
		}
		all = append(all, got...)
	}
	if len(all) != len(d.entries) {
		return nil, fmt.Errorf("reference learned %d of %d", len(all), len(d.entries))
	}
	d.heads = ref.Heads()
	if len(d.heads) < 2 {
		return nil, fmt.Errorf("fixture should end with concurrent heads, got %d", len(d.heads))
	}
	sort.Slice(all, func(i, j int) bool { return entryLess(all[i], all[j]) })
	for _, e := range all {
		d.order = append(d.order, e.CID.String())
	}
	other, err := Open("other-log", track(NewMemBlockStore()), NewMemState(), fuzzKey(tb, 1))
	if err != nil {
		return nil, err
	}
	_, d.foreign, err = other.Append(ctx, []byte("foreign"))
	if err != nil {
		return nil, err
	}
	return d, nil
}

// FuzzDecode feeds arbitrary bytes to Decode: it must never panic, and
// whatever it accepts must be a canonical, correctly signed block.
func FuzzDecode(f *testing.F) {
	d := buildFuzzDAG(f)
	for _, raw := range d.raws {
		f.Add(raw)
	}
	f.Add(d.foreign)
	r := d.raws[len(d.raws)-1]
	f.Add([]byte{})
	f.Add([]byte("null"))
	f.Add([]byte("not json"))
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"v":1}`))
	f.Add([]byte(`{"v":1,"log":"x","prev":["zzz"],"clock":1,"author":"x","body":"","sig":""}`))
	f.Add([]byte(`{"v":1,"log":"x","prev":null,"clock":18446744073709551615,"author":"","body":null,"sig":null}`))
	f.Add(append([]byte(" "), r...))
	f.Add(append(append([]byte(nil), r...), '\n'))
	f.Add(append(append([]byte(nil), r...), r...))
	f.Add(bytes.Replace(r, []byte(`"v":2`), []byte(`"v":1`), 1))
	f.Add(bytes.Replace(r, []byte(`"v":2`), []byte(`"v":3`), 1))
	f.Add(bytes.Replace(r, []byte(`"payload":"`), []byte(`"payload":"x`), 1))
	f.Add(bytes.Replace(r, []byte(`"drop":[]`), []byte(`"drop":["bafkreiaewhyqsxiddvuexo2hbbcdgdgbhkhwqljxzjeasqknznbzopyyyy"]`), 1))
	f.Add(bytes.Replace(r, []byte(`"epoch":0`), []byte(`"epoch":18446744073709551616`), 1))
	f.Add(legacyEntry(f, fuzzKey(f, 1), testLog, nil, 1, []byte("old")))
	f.Add(legacyEntry(f, fuzzKey(f, 1), testLog, nil, 1, nil))
	f.Add(bytes.Replace(r, []byte(`"clock":`), []byte(`"clock":0`), 1))
	f.Add(bytes.Replace(r, []byte(`"sig":"`), []byte(`"sig":"A`), 1))
	f.Add(bytes.Replace(r, []byte(`"payload":`), []byte(`"x":1,"payload":`), 1))
	f.Add(r[:len(r)/2])

	f.Fuzz(func(t *testing.T, raw []byte) {
		e, err := Decode(raw)
		if err != nil {
			if e != nil {
				t.Fatal("Decode returned both an entry and an error")
			}
			return
		}
		if len(raw) > MaxEntrySize {
			t.Fatalf("accepted oversized block (%d bytes)", len(raw))
		}
		if !e.CID.Equals(blockCID(raw)) {
			t.Fatalf("CID %s does not match block", e.CID)
		}
		if e.Clock < 1 || e.LogID == "" || (e.v == 1) != (e.Body != nil) || len(e.Drop) > MaxDrop {
			t.Fatalf("accepted invalid entry %+v", e)
		}
		canon, err := encode(e, e.Sig)
		if err != nil || !bytes.Equal(canon, raw) {
			t.Fatalf("accepted non-canonical block:\n%q\n%q", raw, canon)
		}
		for i := 1; i < len(e.Prev); i++ {
			if e.Prev[i-1].String() >= e.Prev[i].String() {
				t.Fatalf("prev not strictly sorted: %v", e.Prev)
			}
		}
		pub, err := e.Author.ExtractPublicKey()
		if err != nil {
			t.Fatal(err)
		}
		unsigned, _ := encode(e, nil)
		if ok, _ := pub.Verify(unsigned, e.Sig); !ok {
			t.Fatal("accepted bad signature")
		}
		// Decoding is deterministic.
		e2, err := Decode(raw)
		if err != nil || !e2.CID.Equals(e.CID) {
			t.Fatalf("second Decode: %v", err)
		}
	})
}

// FuzzIngestOrder drives one receiver with a fuzz-chosen sequence of
// operations over a fixed DAG: ingest entries in any order and any number
// of times, ingest corrupted, truncated, garbage and foreign blocks, run
// Sync(nil, 0) and reopen the Log over the same state. After finally
// delivering every entry, the receiver must have learned each entry exactly
// once, end up with the same heads and the same (Clock, Author, CID) order
// as a reference node, and keep the head invariant throughout. No panics.
//
// Input: pairs of bytes (op, arg).
func FuzzIngestOrder(f *testing.F) {
	d := buildFuzzDAG(f)
	n := len(d.entries)
	inOrder := make([]byte, 0, 2*n)
	reversed := make([]byte, 0, 2*n)
	dups := make([]byte, 0, 4*n)
	for i := range n {
		inOrder = append(inOrder, 0, byte(i))
		reversed = append(reversed, 0, byte(n-1-i))
		dups = append(dups, 0, byte(i), 0, byte(i))
	}
	f.Add([]byte{})
	f.Add(inOrder)
	f.Add(reversed)
	f.Add(dups)
	f.Add([]byte{0, 5, 1, 5, 0, 9, 4, 0, 2, 3, 0, 1, 5, 0, 3, 7, 0, 12, 6, 0, 0, 0})
	f.Add([]byte{0, 14, 5, 0, 0, 7, 3, 0, 0, 3, 5, 0, 0, 1, 1, 200, 2, 0})
	f.Add([]byte{3, 0, 1, 99, 2, 14, 4, 0, 0, 14, 0, 13, 6, 0, 5, 0})

	f.Fuzz(func(t *testing.T, ops []byte) {
		if len(ops) > 400 {
			ops = ops[:400]
		}
		ctx := context.Background()
		bs, st := NewMemBlockStore(), NewMemState()
		key := fuzzKey(t, 200)
		open := func() *Log {
			l, err := Open(testLog, bs, st, key)
			if err != nil {
				t.Fatal(err)
			}
			return l
		}
		l := open()
		learned := map[string]int{}
		record := func(got []*Entry) {
			if !sort.SliceIsSorted(got, func(i, j int) bool { return entryLess(got[i], got[j]) }) {
				t.Fatal("returned entries not sorted")
			}
			for _, e := range got {
				learned[e.CID.String()]++
				if learned[e.CID.String()] > 1 {
					t.Fatalf("entry %s returned twice", e.CID)
				}
			}
		}
		ingest := func(raw []byte) {
			got, _ := l.Ingest(ctx, raw, pl(raw)) // missing parents -> error, entries kept
			record(got)
		}

		for i := 0; i+1 < len(ops); i += 2 {
			op, arg := ops[i]%8, int(ops[i+1])
			switch op {
			case 0, 1: // ingest an entry (most common)
				ingest(d.raws[arg%n])
			case 2: // ingest an entry without its payload: fetched, or not learned yet
				got, _ := l.Ingest(ctx, d.raws[arg%n], nil)
				record(got)
			case 3: // flip one bit of an entry
				raw := append([]byte(nil), d.raws[arg%n]...)
				pos := (arg * 7) % len(raw)
				raw[pos] ^= 1 << (arg % 8)
				ingest(raw)
			case 4: // truncated entry
				raw := d.raws[arg%n]
				ingest(raw[:(arg*3)%len(raw)])
			case 5: // foreign log / garbage
				if arg%2 == 0 {
					ingest(d.foreign)
				} else {
					ingest(ops)
				}
			case 6: // resume holes
				got, _ := l.Sync(ctx, nil, 0)
				record(got)
			case 7: // restart over the same state
				l = open()
			}
			checkHeadInvariant(t, d, l, st)
		}

		// Deliver everything (creation order is topological), then resume.
		for _, raw := range d.raws {
			ingest(raw)
		}
		got, err := l.Sync(ctx, nil, 0)
		if err != nil {
			t.Fatalf("final sync: %v", err)
		}
		record(got)
		checkHeadInvariant(t, d, l, st)

		if len(learned) != n {
			t.Fatalf("learned %d of %d entries", len(learned), n)
		}
		var es []*Entry
		for _, e := range d.entries {
			if learned[e.CID.String()] != 1 {
				t.Fatalf("entry %s learned %d times", e.CID, learned[e.CID.String()])
			}
			if ok, _ := st.IsKnown(testLog, e.CID); !ok {
				t.Fatalf("entry %s not marked known", e.CID)
			}
			es = append(es, e)
		}
		if !sameCids(l.Heads(), d.heads) {
			t.Fatalf("heads %v, want %v", l.Heads(), d.heads)
		}
		if persisted, _ := st.Heads(testLog); !sameCids(persisted, d.heads) {
			t.Fatalf("persisted heads %v, want %v", persisted, d.heads)
		}
		sort.Slice(es, func(i, j int) bool { return entryLess(es[i], es[j]) })
		for i, e := range es {
			if e.CID.String() != d.order[i] {
				t.Fatalf("order differs at %d", i)
			}
		}
		// The retracted payload is not stored, whatever the order.
		if ok, _ := bs.Has(ctx, d.droppedPayload); ok {
			t.Fatal("retracted payload stored")
		}
		// Appending after convergence merges all heads.
		e, _, err := l.Append(ctx, []byte("merge"))
		if err != nil {
			t.Fatal(err)
		}
		if !sameCids(e.Prev, d.heads) {
			t.Fatalf("merge prev %v, want %v", e.Prev, d.heads)
		}
	})
}

// checkHeadInvariant: heads are exactly the known (or pending) DAG entries
// that no known entry points at; in particular no head is a prev of a known
// entry, and every head is an entry of the DAG.
func checkHeadInvariant(t *testing.T, d *fuzzDAG, l *Log, st *MemState) {
	t.Helper()
	valid := map[cid.Cid]*Entry{}
	for _, e := range d.entries {
		valid[e.CID] = e
	}
	heads := l.Heads()
	inHeads := map[cid.Cid]bool{}
	for _, h := range heads {
		if valid[h] == nil {
			t.Fatalf("head %s is not a DAG entry", h)
		}
		inHeads[h] = true
	}
	referenced := map[cid.Cid]bool{}
	for _, e := range d.entries {
		if ok, _ := st.IsKnown(testLog, e.CID); ok {
			for _, p := range e.Prev {
				referenced[p] = true
			}
		}
	}
	for _, e := range d.entries {
		known, _ := st.IsKnown(testLog, e.CID)
		switch {
		case inHeads[e.CID] && referenced[e.CID]:
			t.Fatalf("head %s is a prev of a known entry", e.CID)
		case known && !referenced[e.CID] && !inHeads[e.CID]:
			t.Fatalf("known unreferenced entry %s is not a head", e.CID)
		}
	}
}
