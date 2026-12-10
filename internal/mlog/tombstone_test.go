package mlog

import (
	"context"
	"testing"

	"github.com/ipfs/go-cid"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
)

// legacyEntry builds a signed version 1 entry block (body inline), as
// written by earlier builds.
func legacyEntry(tb testing.TB, key crypto.PrivKey, logID string, prev []cid.Cid, clock uint64, body []byte) []byte {
	tb.Helper()
	author, err := peer.IDFromPrivateKey(key)
	if err != nil {
		tb.Fatal(err)
	}
	e := &Entry{LogID: logID, Prev: sortCids(prev), Clock: clock, Author: author, Body: body, v: 1}
	unsigned, err := encode(e, nil)
	if err != nil {
		tb.Fatal(err)
	}
	sig, err := key.Sign(unsigned)
	if err != nil {
		tb.Fatal(err)
	}
	raw, err := encode(e, sig)
	if err != nil {
		tb.Fatal(err)
	}
	return raw
}

func TestLegacyV1Entries(t *testing.T) {
	ctx := context.Background()
	w := newNode(t, testLog)
	raw1 := legacyEntry(t, w.key, testLog, nil, 1, []byte("old"))
	c1 := blockCID(raw1)
	raw2 := legacyEntry(t, w.key, testLog, []cid.Cid{c1}, 2, []byte("older"))
	d, err := Decode(raw2)
	if err != nil || string(d.Body) != "older" || d.Payload.Defined() || d.Epoch != 0 {
		t.Fatalf("decode v1: %+v %v", d, err)
	}
	if _, err := w.log.Ingest(ctx, raw1, nil); err != nil {
		t.Fatal(err)
	}
	got, err := w.log.Ingest(ctx, raw2, nil)
	if err != nil || len(got) != 1 || string(got[0].Body) != "older" {
		t.Fatalf("ingest v1: %v %v", got, err)
	}
	// A v2 entry on top of a v1 history; it can drop a v1 entry (hidden,
	// although the inline body cannot be deleted).
	e3, _, err := w.log.AppendDraft(ctx, Draft{Body: []byte("new"), Drop: []cid.Cid{c1}})
	if err != nil || e3.Clock != 3 {
		t.Fatalf("append on v1: %+v %v", e3, err)
	}
	g, err := w.log.Get(ctx, c1)
	if err != nil || !g.Dropped || g.Body != nil {
		t.Fatalf("dropped v1: %+v %v", g, err)
	}
}

func TestTombstone(t *testing.T) {
	ctx := context.Background()
	a := newNode(t, testLog)
	b := newNode(t, testLog)
	e1, raw1 := a.append(t, "oops, my password")
	e2, raw2 := b.append(t, "b's message")
	if _, err := b.log.Ingest(ctx, raw1, e1.Body); err != nil {
		t.Fatal(err)
	}
	// b tries to drop a's entry: no effect anywhere.
	_, rawFake, err := b.log.AppendDraft(ctx, Draft{Drop: []cid.Cid{e1.CID}})
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := b.bs.Has(ctx, e1.Payload); !ok {
		t.Fatal("foreign drop deleted the payload locally")
	}
	if _, err := a.log.Ingest(ctx, raw2, e2.Body); err != nil {
		t.Fatal(err)
	}
	if _, err := a.log.Ingest(ctx, rawFake, nil); err != nil {
		t.Fatal(err)
	}
	if g, err := a.log.Get(ctx, e1.CID); err != nil || g.Dropped || string(g.Body) != "oops, my password" {
		t.Fatalf("foreign drop applied: %+v %v", g, err)
	}

	// a drops its own entry: the payload is deleted at a, and at b once
	// the tombstone arrives.
	tomb, rawT, err := a.log.AppendDraft(ctx, Draft{Drop: []cid.Cid{e1.CID}})
	if err != nil || tomb.Payload.Defined() || len(tomb.Drop) != 1 {
		t.Fatalf("tombstone: %+v %v", tomb, err)
	}
	if ok, _ := a.bs.Has(ctx, e1.Payload); ok {
		t.Fatal("own payload not deleted")
	}
	got, err := b.log.Ingest(ctx, rawT, nil)
	if err != nil || len(got) != 1 || len(got[0].Drop) != 1 {
		t.Fatalf("ingest tombstone: %v %v", got, err)
	}
	if ok, _ := b.bs.Has(ctx, e1.Payload); ok {
		t.Fatal("payload kept after tombstone")
	}
	if g, err := b.log.Get(ctx, e1.CID); err != nil || !g.Dropped || g.Body != nil {
		t.Fatalf("Get dropped: %+v %v", g, err)
	}
	// A re-broadcast payload is not stored again.
	if _, err := b.log.Ingest(ctx, raw1, e1.Body); err != nil {
		t.Fatal(err)
	}
	if ok, _ := b.bs.Has(ctx, e1.Payload); ok {
		t.Fatal("dropped payload stored again")
	}

	// A newcomer syncing from the heads never asks for the dropped payload
	// and still walks through its skeleton to older history.
	m, _ := a.append(t, "after")
	r := newNode(t, testLog)
	var fetched []cid.Cid
	r.bs.Remote = func(ctx context.Context, c cid.Cid) ([]byte, error) {
		fetched = append(fetched, c)
		return a.bs.Get(ctx, c)
	}
	got, err = r.log.Sync(ctx, []cid.Cid{m.CID}, 0)
	if err != nil || len(got) != 5 {
		t.Fatalf("newcomer: %d entries, %v", len(got), err)
	}
	for _, c := range fetched {
		if c.Equals(e1.Payload) {
			t.Fatal("dropped payload requested")
		}
	}
	for _, e := range got {
		if e.CID.Equals(e1.CID) != e.Dropped {
			t.Fatalf("entry %s dropped=%v", e.CID, e.Dropped)
		}
	}
}

func TestTombstoneBeforeTarget(t *testing.T) {
	ctx := context.Background()
	a := newNode(t, testLog)
	e1, raw1 := a.append(t, "secret")
	_, rawT, err := a.log.AppendDraft(ctx, Draft{Drop: []cid.Cid{e1.CID}})
	if err != nil {
		t.Fatal(err)
	}
	// The receiver gets the tombstone first; its parent is not reachable.
	r := newNode(t, testLog)
	if _, err := r.log.Ingest(ctx, rawT, nil); err == nil {
		t.Fatal("expected a fetch error for the missing parent")
	}
	// Then the target arrives with its payload (someone kept it): it is
	// learned as dropped and the payload is not stored.
	got, err := r.log.Ingest(ctx, raw1, e1.Body)
	if err != nil {
		t.Fatal(err)
	}
	var target *Entry
	for _, e := range got {
		if e.CID.Equals(e1.CID) {
			target = e
		}
	}
	if target == nil || !target.Dropped || target.Body != nil {
		t.Fatalf("target: %+v", got)
	}
	if ok, _ := r.bs.Has(ctx, e1.Payload); ok {
		t.Fatal("dropped payload stored")
	}
}

func TestMissingPayloadNotLearned(t *testing.T) {
	ctx := context.Background()
	a, es, raws := chain(t, 2)
	r := newNode(t, testLog)
	if _, err := r.log.Ingest(ctx, raws[0], nil); err == nil {
		t.Fatal("expected payload fetch error")
	}
	if r.st.KnownCount(testLog) != 0 || len(r.log.Heads()) != 0 {
		t.Fatal("entry without payload learned")
	}
	r.bs.Remote = func(ctx context.Context, c cid.Cid) ([]byte, error) { return a.bs.Get(ctx, c) }
	got, err := r.log.Ingest(ctx, raws[1], nil)
	if err != nil || len(got) != 2 || string(got[0].Body) != "msg 1" {
		t.Fatalf("retry: %v %v", got, err)
	}
	wantHeads(t, r.log, es[1].CID)
}

func TestBadDraft(t *testing.T) {
	ctx := context.Background()
	w := newNode(t, testLog)
	many := make([]cid.Cid, MaxDrop+1)
	for i := range many {
		many[i] = blockCID([]byte{byte(i)})
	}
	if _, _, err := w.log.AppendDraft(ctx, Draft{Drop: many}); err == nil {
		t.Fatal("too many drops accepted")
	}
	idCid, _ := cid.Decode("bafkqaaa") // identity hash
	if _, _, err := w.log.AppendDraft(ctx, Draft{Drop: []cid.Cid{idCid}}); err == nil {
		t.Fatal("identity drop cid accepted")
	}
}
