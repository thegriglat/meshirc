// Package mlog implements an append-only, signed Merkle-DAG log stored as
// raw IPFS blocks (in the spirit of OrbitDB's ipfs-log, much simpler).
//
// Each channel has one log. An entry points at the heads its author knew
// (Prev), carries a Lamport clock, an opaque body (already encrypted by the
// caller, stored as a separate payload block), an opaque epoch number and
// the author's signature. Entries are never edited.
//
// Payloads and tombstones: the entry block (the "skeleton") holds only the
// CID of its payload, so a payload can be retracted without breaking the
// DAG. An entry may list in Drop earlier entries of the same author whose
// payloads it retracts (a tombstone); drops naming other authors' entries
// have no effect. A retracted payload is never fetched, is deleted from the
// local BlockStore (so it is no longer served to peers) and its entry is
// returned with Dropped set and no Body. The skeleton stays, so syncing
// walks through it as before. A tombstone that arrives before its target
// works too: drops are persisted in State and checked when the target is
// learned, and Sync fetches payloads only after the whole walk, so a
// tombstone found anywhere in the same walk applies.
//
// Syncing: whoever learns a new head CID walks Prev links, fetching missing
// blocks through the BlockStore (which may hit the network via bitswap),
// verifies each entry and returns the newly learned entries.
//
// Delivery guarantee: every entry is returned by Sync/Ingest at least once
// per State, and at most once while the process runs. Across a crash it may
// be returned again: a commit persists the new heads (State.SetHeads) before
// marking the new entries known (State.MarkKnown), so a crash in between
// leaves persisted heads that reach unknown entries. The next Log opened over
// the same State and BlockStore finds them (see ensureFrontier) and the next
// Sync or Ingest of any kind returns them again. Callers must therefore
// treat returned entries idempotently, deduplicating by CID (store.AddMessage
// does).
package mlog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"sync"

	"github.com/ipfs/go-cid"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	mh "github.com/multiformats/go-multihash"
)

// BlockStore stores raw blocks addressed by CID (raw codec 0x55, sha2-256).
// Get may block while fetching from the network; it must honour ctx.
type BlockStore interface {
	Put(ctx context.Context, data []byte) (cid.Cid, error)
	Get(ctx context.Context, c cid.Cid) ([]byte, error)
	Has(ctx context.Context, c cid.Cid) (bool, error)
	// Delete removes a locally stored block; no error if it is absent.
	Delete(ctx context.Context, c cid.Cid) error
}

// State persists per-log bookkeeping: which entries were already processed
// and the current heads. Implemented by store.Store (SQLite); MemState is an
// in-memory implementation for tests.
//
// Write order: Log always calls SetHeads before MarkKnown for the entries a
// commit learns, so the persisted heads may reference entries that are not
// (yet) known. Log treats such entries as pending and redelivers them (see
// the package doc). The two calls need not be atomic; MarkKnown must be
// idempotent.
//
// Drops: AddDrop records that author retracted the payload of target (an
// entry named in the Drop field of one of author's entries). IsDropped
// reports whether such a record exists for exactly that author, so a drop
// only takes effect on the dropping author's own entries. AddDrop must be
// idempotent.
type State interface {
	IsKnown(logID string, c cid.Cid) (bool, error)
	MarkKnown(logID string, c cid.Cid, clock uint64) error
	Heads(logID string) ([]cid.Cid, error)
	SetHeads(logID string, heads []cid.Cid) error
	AddDrop(logID string, target cid.Cid, author peer.ID) error
	IsDropped(logID string, target cid.Cid, author peer.ID) (bool, error)
}

// Entry is a decoded, verified log entry.
type Entry struct {
	CID    cid.Cid
	LogID  string
	Prev   []cid.Cid
	Clock  uint64 // 1 + max(clock of Prev), 1 for the first entry
	Author peer.ID
	// Epoch is an opaque number chosen by the author (chat: the key epoch
	// the payload is sealed with). 0 for version 1 entries.
	Epoch uint64
	// Payload is the CID of the payload block; cid.Undef if the entry has
	// no payload or is a version 1 entry (body inline).
	Payload cid.Cid
	// Drop lists earlier entries of the same author whose payloads this
	// entry retracts (a tombstone). Sorted, no duplicates.
	Drop []cid.Cid
	// Body is the payload, opaque to mlog. Entries returned by Sync,
	// Ingest, Append and Get carry it (nil if there is none or it was
	// dropped); Decode leaves it nil for version 2 entries.
	Body []byte
	// Dropped is set when the author retracted the payload: Body is nil
	// and the payload block is not kept.
	Dropped bool
	Sig     []byte

	v int // wire version; 0 means wireVersion
}

// Draft describes an entry for AppendDraft.
type Draft struct {
	Body  []byte    // payload; empty = none
	Epoch uint64    // see Entry.Epoch
	Drop  []cid.Cid // own earlier entries to retract, see Entry.Drop
}

// Wire format (version 2, written by Append): the block bytes are the JSON
// encoding of
//
//	{"v":2,"log":<logID>,"prev":[<cid strings, sorted>],"clock":N,
//	 "author":<peer ID string>,"epoch":N,"payload":<cid string or "">,
//	 "drop":[<cid strings, sorted>],"sig":<base64 std>}
//
// The payload is a separate raw block (CIDv1, raw codec, sha2-256) of at most
// MaxEntrySize bytes. Payload blocks are content-addressed, so identical
// payloads are one block: callers must make payloads unique (sealed bodies
// with random nonces are) or a drop also hides the twins.
//
// Version 1 entries (written by earlier builds) are still accepted:
//
//	{"v":1,"log":…,"prev":[…],"clock":N,"author":…,"body":<base64 std>,"sig":…}
//
// Their body is inline and cannot be deleted from the block; a drop still
// hides it (Dropped, no Body).
//
// The signature covers the same JSON with "sig" set to "". Verification uses
// the public key extracted from the author peer ID (Ed25519 IDs embed it).
// Entries whose log field differs from the Log's ID are rejected.
// MaxEntrySize = 256 KiB; larger blocks are rejected.
const MaxEntrySize = 256 << 10

// MaxDrop bounds the number of entries one entry may drop.
const MaxDrop = 16

// wireVersion is the version Append writes.
const wireVersion = 2

// Log is one channel's log. Safe for concurrent use.
//
// Locking: mu guards heads, clocks, frontier, pending and bad. Network
// fetches during Sync happen without mu held; the results are committed
// under mu (re-checking IsKnown, so concurrent syncs never return the same
// entry twice), so a long Sync never blocks Append. initMu serialises the
// one-off frontier rebuild.
type Log struct {
	id   string
	bs   BlockStore
	st   State
	priv crypto.PrivKey
	self peer.ID

	mu     sync.Mutex
	heads  []cid.Cid
	clocks map[cid.Cid]uint64 // clock cache, only for current heads

	// frontier is the set of CIDs referenced as Prev by known entries but not
	// known themselves (history holes left by maxDepth or fetch errors). It
	// lets Sync(…, 0) resume an incomplete history and keeps late-arriving
	// parents from being mistaken for heads. Rebuilt lazily after Open.
	frontier     map[cid.Cid]struct{}
	frontierInit bool

	// pending holds entries that are already part of the DAG described by
	// the heads but not marked known: left by a crash (or a failed MarkKnown)
	// between SetHeads and MarkKnown. Every Sync/Ingest re-walks them so they
	// are delivered. Rebuilt lazily after Open, together with frontier.
	pending map[cid.Cid]struct{}
	initMu  sync.Mutex

	bad map[cid.Cid]struct{} // blocks that failed verification; never retried
}

// Open opens (or creates) the log logID. priv is the local node key used to
// sign appended entries.
func Open(logID string, bs BlockStore, st State, priv crypto.PrivKey) (*Log, error) {
	if logID == "" {
		return nil, errors.New("mlog: empty log id")
	}
	if bs == nil || st == nil || priv == nil {
		return nil, errors.New("mlog: nil blockstore, state or key")
	}
	self, err := peer.IDFromPrivateKey(priv)
	if err != nil {
		return nil, fmt.Errorf("mlog: peer id from key: %w", err)
	}
	heads, err := st.Heads(logID)
	if err != nil {
		return nil, fmt.Errorf("mlog: load heads: %w", err)
	}
	return &Log{
		id:       logID,
		bs:       bs,
		st:       st,
		priv:     priv,
		self:     self,
		heads:    sortCids(heads),
		clocks:   map[cid.Cid]uint64{},
		frontier: map[cid.Cid]struct{}{},
		pending:  map[cid.Cid]struct{}{},
		bad:      map[cid.Cid]struct{}{},
	}, nil
}

// ID returns the log id.
func (l *Log) ID() string { return l.id }

// Heads returns the current heads (entries no known entry points at). After
// a crash a head may be an entry that is not yet known; it is delivered by
// the next Sync/Ingest.
func (l *Log) Heads() []cid.Cid {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]cid.Cid(nil), l.heads...)
}

// headClock returns the clock of head c, decoding its block if not cached.
// Must be called with l.mu held.
func (l *Log) headClock(ctx context.Context, c cid.Cid) (uint64, error) {
	if clk, ok := l.clocks[c]; ok {
		return clk, nil
	}
	raw, err := l.bs.Get(ctx, c)
	if err != nil {
		return 0, fmt.Errorf("mlog: load head %s: %w", c, err)
	}
	e, err := Decode(raw)
	if err != nil {
		return 0, fmt.Errorf("mlog: decode head %s: %w", c, err)
	}
	l.clocks[c] = e.Clock
	return e.Clock, nil
}

// Append creates, signs and stores a new entry whose Prev = current heads.
// It returns the entry and its raw block (so the caller can broadcast it
// without a bitswap round-trip). Heads become [entry].
//
// The entry is persisted as the new head before it is marked known. If the
// process crashes in between (or MarkKnown fails, in which case Append
// returns an error), the entry is returned by the next Sync/Ingest like a
// remote one.
func (l *Log) Append(ctx context.Context, body []byte) (*Entry, []byte, error) {
	return l.AppendDraft(ctx, Draft{Body: body})
}

// AppendDraft is Append with an epoch and drops. The payload block (d.Body)
// is stored too; the returned raw block is the entry skeleton only, the
// payload to send along is e.Body. Dropped entries (which must be own
// entries to have any effect) have their payloads deleted locally.
func (l *Log) AppendDraft(ctx context.Context, d Draft) (*Entry, []byte, error) {
	if len(d.Body) > MaxEntrySize {
		return nil, nil, fmt.Errorf("mlog: payload too large (%d > %d bytes)", len(d.Body), MaxEntrySize)
	}
	drop := sortCids(d.Drop)
	drop = slices.CompactFunc(drop, func(a, b cid.Cid) bool { return a.Equals(b) })
	if len(drop) > MaxDrop {
		return nil, nil, fmt.Errorf("mlog: too many drops (%d > %d)", len(drop), MaxDrop)
	}
	for _, c := range drop {
		if !validBlockCID(c) {
			return nil, nil, fmt.Errorf("mlog: bad drop cid %s", c)
		}
	}
	// Recover pending entries first: an unknown head that becomes our Prev
	// must be recorded in the frontier so it never turns into a head again.
	if err := l.ensureFrontier(ctx); err != nil {
		return nil, nil, err
	}
	for _, c := range drop {
		if err := l.st.AddDrop(l.id, c, l.self); err != nil {
			return nil, nil, fmt.Errorf("mlog: add drop: %w", err)
		}
	}
	e, raw, err := l.appendLocked(ctx, d.Body, d.Epoch, drop)
	if err != nil {
		return nil, nil, err
	}
	l.deleteDropped(ctx, []*Entry{e})
	return e, raw, nil
}

func (l *Log) appendLocked(ctx context.Context, body []byte, epoch uint64, drop []cid.Cid) (*Entry, []byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	prev := append([]cid.Cid(nil), l.heads...)
	var maxClock uint64
	for _, h := range prev {
		clk, err := l.headClock(ctx, h)
		if err != nil {
			return nil, nil, err
		}
		maxClock = max(maxClock, clk)
	}
	e := &Entry{
		LogID:  l.id,
		Prev:   sortCids(prev),
		Clock:  maxClock + 1,
		Author: l.self,
		Epoch:  epoch,
		Drop:   drop,
	}
	if len(body) > 0 {
		e.Body = append([]byte(nil), body...)
		e.Payload = blockCID(e.Body)
		pc, err := l.bs.Put(ctx, e.Body)
		if err != nil {
			return nil, nil, fmt.Errorf("mlog: put payload: %w", err)
		}
		if !pc.Equals(e.Payload) {
			return nil, nil, fmt.Errorf("mlog: blockstore returned cid %s, want %s", pc, e.Payload)
		}
	}
	unsigned, err := encode(e, nil)
	if err != nil {
		return nil, nil, err
	}
	sig, err := l.priv.Sign(unsigned)
	if err != nil {
		return nil, nil, fmt.Errorf("mlog: sign: %w", err)
	}
	e.Sig = sig
	raw, err := encode(e, sig)
	if err != nil {
		return nil, nil, err
	}
	if len(raw) > MaxEntrySize {
		return nil, nil, fmt.Errorf("mlog: entry too large (%d > %d bytes)", len(raw), MaxEntrySize)
	}
	e.CID = blockCID(raw)
	c, err := l.bs.Put(ctx, raw)
	if err != nil {
		return nil, nil, fmt.Errorf("mlog: put: %w", err)
	}
	if !c.Equals(e.CID) {
		return nil, nil, fmt.Errorf("mlog: blockstore returned cid %s, want %s", c, e.CID)
	}
	newHeads := []cid.Cid{e.CID}
	if err := l.st.SetHeads(l.id, newHeads); err != nil {
		return nil, nil, fmt.Errorf("mlog: set heads: %w", err)
	}
	l.heads = newHeads
	l.clocks = map[cid.Cid]uint64{e.CID: e.Clock}
	for _, p := range prev {
		if _, ok := l.pending[p]; ok {
			l.frontier[p] = struct{}{} // now referenced by e
		}
	}
	if err := l.st.MarkKnown(l.id, e.CID, e.Clock); err != nil {
		l.pending[e.CID] = struct{}{}
		return nil, nil, fmt.Errorf("mlog: mark known: %w", err)
	}
	return e, raw, nil
}

// Ingest stores a raw entry block received from a peer, together with its
// payload block if given (nil: fetched like any other block), and syncs from
// it (equivalent to Put + PutPayload + Sync([cid])).
//
// Unlike an explicit Sync(…, 0) it does not retry older history holes (see
// Sync), so a broadcast entry is never delayed by unrelated missing blocks.
// It does redeliver pending entries (see Sync).
func (l *Log) Ingest(ctx context.Context, raw, payload []byte) ([]*Entry, error) {
	if len(raw) > MaxEntrySize {
		return nil, fmt.Errorf("mlog: entry too large (%d > %d bytes)", len(raw), MaxEntrySize)
	}
	c, err := l.bs.Put(ctx, raw)
	if err != nil {
		return nil, fmt.Errorf("mlog: put: %w", err)
	}
	if payload != nil {
		if e, err := Decode(raw); err == nil {
			// A bad or unneeded payload is just not stored; the sync
			// fetches a missing one.
			_ = l.PutPayload(ctx, e, payload)
		}
	}
	return l.sync(ctx, []cid.Cid{c}, 0, false)
}

// PutPayload stores the payload block of e received alongside it, unless
// e is already known (nothing to do) or its payload was retracted (a
// retracted payload must never be stored again). A payload that does not
// match e.Payload is rejected.
func (l *Log) PutPayload(ctx context.Context, e *Entry, payload []byte) error {
	if !e.Payload.Defined() || len(payload) > MaxEntrySize || !blockCID(payload).Equals(e.Payload) {
		return errors.New("mlog: payload does not match the entry")
	}
	if known, err := l.st.IsKnown(l.id, e.CID); err != nil || known {
		return err
	}
	if dropped, err := l.st.IsDropped(l.id, e.CID, e.Author); err != nil || dropped {
		return err
	}
	if _, err := l.bs.Put(ctx, payload); err != nil {
		return fmt.Errorf("mlog: put payload: %w", err)
	}
	return nil
}

// Get returns a known entry from local blocks only (never the network),
// with its payload: Body nil and Dropped set if the payload was retracted.
// It fails if the entry or a payload that was not retracted is not stored
// locally.
func (l *Log) Get(ctx context.Context, c cid.Cid) (*Entry, error) {
	has, err := l.bs.Has(ctx, c)
	if err != nil {
		return nil, err
	}
	if !has {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, c)
	}
	raw, err := l.bs.Get(ctx, c)
	if err != nil {
		return nil, err
	}
	e, err := Decode(raw)
	if err != nil {
		return nil, err
	}
	if e.LogID != l.id {
		return nil, fmt.Errorf("mlog: %s belongs to another log", c)
	}
	dropped, err := l.st.IsDropped(l.id, c, e.Author)
	if err != nil {
		return nil, err
	}
	if dropped {
		e.Body, e.Dropped = nil, true
		return e, nil
	}
	if e.Payload.Defined() {
		if has, err := l.bs.Has(ctx, e.Payload); err != nil || !has {
			return nil, fmt.Errorf("%w: payload of %s", ErrNotFound, c)
		}
		if e.Body, err = l.bs.Get(ctx, e.Payload); err != nil {
			return nil, err
		}
	}
	return e, nil
}

// Sync fetches and verifies all entries reachable from heads that are not
// yet known, marks them known, updates the log heads, and returns the newly
// learned entries sorted by (Clock, Author, CID). Invalid entries (bad
// signature, wrong log id, oversized) are skipped and not walked through.
// Fetch errors (ctx timeout etc.) abort the walk; entries already verified
// are still returned and persisted so the next Sync resumes cheaply.
// maxDepth bounds the walk (0 = unlimited) so a fresh joiner can fetch only
// recent history.
//
// Depth: the given heads are at depth 0 and only entries at depth < maxDepth
// are fetched, i.e. maxDepth=1 fetches just the heads. With maxDepth == 0 the
// walk also resumes from history holes left by earlier limited or failed
// syncs (known entries whose Prev was never fetched).
//
// Every Sync and Ingest (any heads, any maxDepth, including Sync(ctx, nil,
// 0)) also returns pending entries: entries reachable from the persisted
// heads that were never marked known because the process crashed between
// SetHeads and MarkKnown (see the package doc). They are found on the first
// operation after Open (Append, Sync or Ingest) from locally stored blocks
// and returned exactly once by the next Sync/Ingest that completes.
//
// Payloads: the walk fetches entry skeletons only. Once it is over, the
// drops of every entry found are recorded (State.AddDrop) and the payloads
// of the found entries that are not dropped are fetched; an entry whose
// payload cannot be fetched is not learned (it stays unknown and is found
// again by a later walk), and the first such error is returned. Payloads of
// dropped entries are deleted locally, also for targets learned earlier.
// So a context that ends during the walk leaves nothing learned from that
// walk (the fetched skeletons stay in the BlockStore and make the retry
// cheap).
func (l *Log) Sync(ctx context.Context, heads []cid.Cid, maxDepth int) ([]*Entry, error) {
	if maxDepth < 0 {
		maxDepth = 0
	}
	return l.sync(ctx, heads, maxDepth, maxDepth == 0)
}

type walkItem struct {
	c     cid.Cid
	depth int
	leaf  bool // don't walk Prev (pending entry: its parents are pending, known or in the frontier)
}

func (l *Log) sync(ctx context.Context, start []cid.Cid, maxDepth int, resume bool) ([]*Entry, error) {
	if err := l.ensureFrontier(ctx); err != nil {
		return nil, err
	}

	queue := make([]walkItem, 0, len(start))
	l.mu.Lock()
	for _, c := range sortCids(keys(l.pending)) {
		queue = append(queue, walkItem{c, 0, true})
	}
	for _, c := range start {
		queue = append(queue, walkItem{c, 0, false})
	}
	if resume {
		for _, c := range sortCids(keys(l.frontier)) {
			queue = append(queue, walkItem{c, 0, false})
		}
	}
	l.mu.Unlock()

	// Walk (BFS) without holding l.mu: fetches may take long.
	visited := map[cid.Cid]struct{}{}
	var found []*Entry
	var newBad []cid.Cid
	var walkErr error
	for len(queue) > 0 {
		it := queue[0]
		queue = queue[1:]
		if _, ok := visited[it.c]; ok {
			continue
		}
		visited[it.c] = struct{}{}
		if !it.c.Defined() || l.isBad(it.c) {
			continue
		}
		known, err := l.st.IsKnown(l.id, it.c)
		if err != nil {
			walkErr = fmt.Errorf("mlog: is known %s: %w", it.c, err)
			break
		}
		if known {
			continue
		}
		if err := ctx.Err(); err != nil {
			walkErr = err
			break
		}
		raw, err := l.bs.Get(ctx, it.c)
		if err != nil {
			walkErr = fmt.Errorf("mlog: fetch %s: %w", it.c, err)
			break
		}
		e, err := Decode(raw)
		if err != nil || !e.CID.Equals(it.c) || e.LogID != l.id {
			// Invalid or foreign: skip and don't walk through it.
			newBad = append(newBad, it.c)
			continue
		}
		found = append(found, e)
		if !it.leaf && (maxDepth == 0 || it.depth+1 < maxDepth) {
			for _, p := range e.Prev {
				queue = append(queue, walkItem{p, it.depth + 1, false})
			}
		}
	}

	found, payErr := l.loadPayloads(ctx, found)
	if walkErr == nil {
		walkErr = payErr
	}
	learned, err := l.commit(found, newBad)
	if err == nil {
		err = walkErr
	}
	l.deleteDropped(ctx, learned)
	sort.Slice(learned, func(i, j int) bool { return entryLess(learned[i], learned[j]) })
	return learned, err
}

// loadPayloads records the drops of found entries and fills in the payloads
// of the ones not dropped. It returns the entries ready to be learned: those
// whose payload could not be fetched are left out (first error returned).
func (l *Log) loadPayloads(ctx context.Context, found []*Entry) ([]*Entry, error) {
	type key struct {
		target cid.Cid
		author peer.ID
	}
	drops := map[key]bool{}
	var firstErr error
	setErr := func(err error) {
		if firstErr == nil {
			firstErr = err
		}
	}
	for _, e := range found {
		for _, t := range e.Drop {
			if err := l.st.AddDrop(l.id, t, e.Author); err != nil {
				setErr(fmt.Errorf("mlog: add drop: %w", err))
			}
			drops[key{t, e.Author}] = true
		}
	}
	out := make([]*Entry, 0, len(found))
	for _, e := range found {
		dropped := drops[key{e.CID, e.Author}]
		if !dropped {
			var err error
			if dropped, err = l.st.IsDropped(l.id, e.CID, e.Author); err != nil {
				setErr(fmt.Errorf("mlog: is dropped %s: %w", e.CID, err))
				continue
			}
		}
		switch {
		case dropped:
			e.Body, e.Dropped = nil, true
			if e.Payload.Defined() {
				if err := l.bs.Delete(ctx, e.Payload); err != nil {
					setErr(fmt.Errorf("mlog: delete payload of %s: %w", e.CID, err))
				}
			}
		case e.Payload.Defined():
			b, err := l.bs.Get(ctx, e.Payload)
			if err == nil && !blockCID(b).Equals(e.Payload) {
				err = errors.New("payload does not match its cid")
			}
			if err != nil {
				setErr(fmt.Errorf("mlog: fetch payload of %s: %w", e.CID, err))
				continue
			}
			e.Body = b
		}
		out = append(out, e)
	}
	return out, firstErr
}

// deleteDropped deletes the locally stored payloads of the entries that es
// drop, when the target is stored locally and has the same author (drops of
// other authors' entries have no effect). Best effort: a payload left over
// by an error is still never returned (IsDropped is checked on every read).
func (l *Log) deleteDropped(ctx context.Context, es []*Entry) {
	for _, d := range es {
		for _, t := range d.Drop {
			has, err := l.bs.Has(ctx, t)
			if err != nil || !has {
				continue
			}
			raw, err := l.bs.Get(ctx, t)
			if err != nil {
				continue
			}
			e, err := Decode(raw)
			if err != nil || e.Author != d.Author || !e.Payload.Defined() {
				continue
			}
			_ = l.bs.Delete(ctx, e.Payload)
		}
	}
}

func (l *Log) isBad(c cid.Cid) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, ok := l.bad[c]
	return ok
}

// commit persists the entries found by a walk and recomputes heads and the
// frontier, under l.mu.
//
// Head rule: heads' = (heads ∪ new) \ R, where R = frontier ∪ prevs(new).
// Invariant: the frontier holds every unknown CID referenced by a known or
// pending entry. So a newly learned entry that some already-known entry
// points at (a parent arriving after its child, however late, even if the
// child is no longer a head) is in R and never becomes a head; and an old
// head can only be referenced by an entry that is new in this commit.
//
// Write order: SetHeads first, then MarkKnown for each new entry, so a crash
// in between leaves the entries pending (redelivered) rather than known but
// unreachable from the persisted heads (lost). If SetHeads fails nothing is
// learned. If MarkKnown fails, the entries not yet marked stay pending and
// are returned by a later Sync/Ingest instead of this one.
func (l *Log) commit(found []*Entry, newBad []cid.Cid) ([]*Entry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	for _, c := range newBad {
		l.bad[c] = struct{}{}
		delete(l.frontier, c)
		delete(l.pending, c)
	}

	var learned []*Entry
	var firstErr error
	seen := map[cid.Cid]struct{}{}
	for _, e := range found {
		if _, dup := seen[e.CID]; dup {
			continue
		}
		seen[e.CID] = struct{}{}
		// A concurrent Sync may have learned it meanwhile.
		known, err := l.st.IsKnown(l.id, e.CID)
		if err != nil {
			firstErr = fmt.Errorf("mlog: is known %s: %w", e.CID, err)
			break
		}
		if known {
			continue
		}
		learned = append(learned, e)
	}
	if len(learned) == 0 {
		return nil, firstErr
	}

	newSet := make(map[cid.Cid]struct{}, len(learned))
	for _, e := range learned {
		newSet[e.CID] = struct{}{}
	}
	referenced := make(map[cid.Cid]struct{}, len(l.frontier))
	for c := range l.frontier {
		referenced[c] = struct{}{}
	}
	for _, e := range learned {
		for _, p := range e.Prev {
			referenced[p] = struct{}{}
		}
	}

	var heads []cid.Cid
	inHeads := map[cid.Cid]struct{}{}
	clocks := map[cid.Cid]uint64{}
	addHead := func(c cid.Cid, clk uint64, haveClk bool) {
		if _, ok := referenced[c]; ok {
			return
		}
		if _, ok := inHeads[c]; ok {
			return
		}
		inHeads[c] = struct{}{}
		heads = append(heads, c)
		if haveClk {
			clocks[c] = clk
		}
	}
	for _, h := range l.heads {
		clk, ok := l.clocks[h]
		addHead(h, clk, ok)
	}
	for _, e := range learned {
		addHead(e.CID, e.Clock, true)
	}
	heads = sortCids(heads)

	// New holes: unknown prevs of new entries.
	var holes []cid.Cid
	for _, e := range learned {
		for _, p := range e.Prev {
			if _, ok := newSet[p]; ok {
				continue
			}
			if _, ok := l.bad[p]; ok {
				continue
			}
			known, err := l.st.IsKnown(l.id, p)
			if err != nil || !known {
				// On error conservatively record a hole; a walk re-checks it.
				holes = append(holes, p)
			}
		}
	}

	// 1. Persist heads. On failure nothing changes: the entries stay unknown
	// and will be found again by a later walk.
	if err := l.st.SetHeads(l.id, heads); err != nil {
		if firstErr == nil {
			firstErr = fmt.Errorf("mlog: set heads: %w", err)
		}
		return nil, firstErr
	}
	l.heads = heads
	l.clocks = clocks
	for c := range newSet {
		delete(l.frontier, c)
	}
	for _, p := range holes {
		l.frontier[p] = struct{}{}
	}

	// 2. Mark known. Entries not marked stay pending; those that are not
	// heads are referenced within the DAG and go to the frontier, so they
	// cannot become heads when redelivered.
	for i, e := range learned {
		if err := l.st.MarkKnown(l.id, e.CID, e.Clock); err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("mlog: mark known %s: %w", e.CID, err)
			}
			for _, r := range learned[i:] {
				l.pending[r.CID] = struct{}{}
				if _, ok := inHeads[r.CID]; !ok {
					l.frontier[r.CID] = struct{}{}
				}
			}
			learned = learned[:i]
			break
		}
		delete(l.pending, e.CID)
	}
	return learned, firstErr
}

// ensureFrontier rebuilds the frontier and the pending set once per Log by
// walking the locally stored part of the DAG from the persisted heads. Only
// blocks present locally (BlockStore.Has) are read, so it never waits on the
// network. Cost is one pass over the local history, once per process and
// log. It runs on the first Append, Sync or Ingest after Open.
//
// The walk goes through known entries and through unknown entries that are
// stored locally (with their payload, see payloadReady) and valid; the
// latter (and unknown heads, even if not
// stored locally) are pending: committed to the heads but never marked known
// (crash between SetHeads and MarkKnown). Every unknown CID referenced by a
// walked entry is in the frontier.
func (l *Log) ensureFrontier(ctx context.Context) error {
	l.initMu.Lock()
	defer l.initMu.Unlock()
	l.mu.Lock()
	done := l.frontierInit
	heads := append([]cid.Cid(nil), l.heads...)
	l.mu.Unlock()
	if done {
		return nil
	}

	type item struct {
		c    cid.Cid
		head bool
	}
	stack := make([]item, 0, len(heads))
	for _, h := range heads {
		stack = append(stack, item{h, true})
	}
	frontier := map[cid.Cid]struct{}{}
	pending := map[cid.Cid]struct{}{}
	unknown := map[cid.Cid]struct{}{}
	visited := map[cid.Cid]struct{}{}
	for len(stack) > 0 {
		it := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if _, ok := visited[it.c]; ok {
			if _, unk := unknown[it.c]; unk && !it.head {
				frontier[it.c] = struct{}{}
			}
			continue
		}
		visited[it.c] = struct{}{}
		if err := ctx.Err(); err != nil {
			return err
		}
		known, err := l.st.IsKnown(l.id, it.c)
		if err != nil {
			return fmt.Errorf("mlog: is known %s: %w", it.c, err)
		}
		if !known {
			unknown[it.c] = struct{}{}
			if !it.head {
				frontier[it.c] = struct{}{}
			}
		}
		has, err := l.bs.Has(ctx, it.c)
		if err != nil {
			return fmt.Errorf("mlog: has %s: %w", it.c, err)
		}
		if !has {
			if !known && it.head {
				pending[it.c] = struct{}{}
			}
			continue
		}
		raw, err := l.bs.Get(ctx, it.c)
		if err != nil {
			return fmt.Errorf("mlog: get %s: %w", it.c, err)
		}
		e, err := Decode(raw)
		if err != nil || !e.CID.Equals(it.c) || e.LogID != l.id {
			continue // stays in the frontier if referenced; a walk marks it bad
		}
		if !known {
			// A commit only follows a complete payload phase, so an entry
			// left by a crash has its payload stored (or retracted). A
			// skeleton without one was fetched by a walk that then failed:
			// a plain hole, like a block not stored at all.
			ok, err := l.payloadReady(ctx, e)
			if err != nil {
				return err
			}
			if !ok {
				if it.head {
					pending[it.c] = struct{}{}
				}
				continue
			}
			pending[it.c] = struct{}{}
		}
		for _, p := range e.Prev {
			stack = append(stack, item{p, false})
		}
	}

	// No commit or Append can have run meanwhile (both happen only after
	// ensureFrontier, serialised by initMu), so the computed sets are still
	// accurate.
	l.mu.Lock()
	for c := range frontier {
		l.frontier[c] = struct{}{}
	}
	for c := range pending {
		l.pending[c] = struct{}{}
	}
	l.frontierInit = true
	l.mu.Unlock()
	return nil
}

// payloadReady reports whether e's payload needs no fetch: none, inline
// (v1), retracted or stored locally.
func (l *Log) payloadReady(ctx context.Context, e *Entry) (bool, error) {
	if !e.Payload.Defined() {
		return true, nil
	}
	if dropped, err := l.st.IsDropped(l.id, e.CID, e.Author); err != nil || dropped {
		return dropped, err
	}
	return l.bs.Has(ctx, e.Payload)
}

// --- wire format ---

// wireEntryV1 fixes the JSON field order of version 1; []byte fields encode
// as base64 std.
type wireEntryV1 struct {
	V      int      `json:"v"`
	Log    string   `json:"log"`
	Prev   []string `json:"prev"`
	Clock  uint64   `json:"clock"`
	Author string   `json:"author"`
	Body   []byte   `json:"body"`
	Sig    []byte   `json:"sig"`
}

// wireEntry fixes the JSON field order of version 2.
type wireEntry struct {
	V       int      `json:"v"`
	Log     string   `json:"log"`
	Prev    []string `json:"prev"`
	Clock   uint64   `json:"clock"`
	Author  string   `json:"author"`
	Epoch   uint64   `json:"epoch"`
	Payload string   `json:"payload"`
	Drop    []string `json:"drop"`
	Sig     []byte   `json:"sig"`
}

func cidStrings(cs []cid.Cid) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.String()
	}
	sort.Strings(out)
	return out
}

// encode returns the canonical block bytes of e with the given signature
// (nil = the unsigned form that is signed).
func encode(e *Entry, sig []byte) ([]byte, error) {
	if sig == nil {
		sig = []byte{}
	}
	var w any
	switch e.v {
	case 1:
		body := e.Body
		if body == nil {
			body = []byte{}
		}
		w = wireEntryV1{V: 1, Log: e.LogID, Prev: cidStrings(e.Prev), Clock: e.Clock,
			Author: e.Author.String(), Body: body, Sig: sig}
	case 0, wireVersion:
		payload := ""
		if e.Payload.Defined() {
			payload = e.Payload.String()
		}
		w = wireEntry{V: wireVersion, Log: e.LogID, Prev: cidStrings(e.Prev), Clock: e.Clock,
			Author: e.Author.String(), Epoch: e.Epoch, Payload: payload, Drop: cidStrings(e.Drop), Sig: sig}
	default:
		return nil, fmt.Errorf("mlog: unsupported entry version %d", e.v)
	}
	b, err := json.Marshal(w)
	if err != nil {
		return nil, fmt.Errorf("mlog: encode: %w", err)
	}
	return b, nil
}

func blockCID(raw []byte) cid.Cid {
	h, err := mh.Sum(raw, mh.SHA2_256, -1)
	if err != nil {
		panic(err) // sha2-256 is always available
	}
	return cid.NewCidV1(cid.Raw, h)
}

// validBlockCID reports whether c has the form of the CIDs mlog produces
// (CIDv1, raw codec, sha2-256). Other forms are refused as payload or drop
// references: an identity-hash CID, for one, would embed its data and could
// never be deleted.
func validBlockCID(c cid.Cid) bool {
	if !c.Defined() {
		return false
	}
	p := c.Prefix()
	return p.Version == 1 && p.Codec == cid.Raw && p.MhType == mh.SHA2_256 && p.MhLength == 32
}

// parseCids decodes a sorted, duplicate-free list of block CIDs.
func parseCids(strs []string, what string, block bool) ([]cid.Cid, error) {
	out := make([]cid.Cid, len(strs))
	for i, s := range strs {
		c, err := cid.Decode(s)
		if err != nil {
			return nil, fmt.Errorf("mlog: bad %s %q: %w", what, s, err)
		}
		if block && !validBlockCID(c) {
			return nil, fmt.Errorf("mlog: bad %s %q: not a raw sha2-256 CIDv1", what, s)
		}
		if i > 0 && s <= strs[i-1] {
			return nil, fmt.Errorf("mlog: %s not sorted or has duplicates", what)
		}
		out[i] = c
	}
	return out, nil
}

// Decode parses and verifies a raw entry block without touching any state.
// For version 2 entries Body is nil (the payload is a separate block).
//
// Besides the documented checks it requires the block to be in canonical
// form (byte-identical to what Append produces), so one signed entry cannot
// be re-encoded into blocks with different CIDs.
func Decode(raw []byte) (*Entry, error) {
	if len(raw) > MaxEntrySize {
		return nil, fmt.Errorf("mlog: entry too large (%d > %d bytes)", len(raw), MaxEntrySize)
	}
	var hdr struct {
		V int `json:"v"`
	}
	if err := json.Unmarshal(raw, &hdr); err != nil {
		return nil, fmt.Errorf("mlog: parse entry: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var (
		w   wireEntry
		e   = &Entry{v: hdr.V}
		err error
	)
	switch hdr.V {
	case 1:
		var w1 wireEntryV1
		if err := dec.Decode(&w1); err != nil {
			return nil, fmt.Errorf("mlog: parse entry: %w", err)
		}
		w = wireEntry{V: 1, Log: w1.Log, Prev: w1.Prev, Clock: w1.Clock, Author: w1.Author, Sig: w1.Sig}
		e.Body = w1.Body
		if e.Body == nil {
			e.Body = []byte{}
		}
	case wireVersion:
		if err := dec.Decode(&w); err != nil {
			return nil, fmt.Errorf("mlog: parse entry: %w", err)
		}
		if w.Payload != "" {
			if e.Payload, err = cid.Decode(w.Payload); err != nil || !validBlockCID(e.Payload) {
				return nil, fmt.Errorf("mlog: bad payload cid %q", w.Payload)
			}
		}
		if len(w.Drop) > MaxDrop {
			return nil, fmt.Errorf("mlog: too many drops (%d > %d)", len(w.Drop), MaxDrop)
		}
		if e.Drop, err = parseCids(w.Drop, "drop", true); err != nil {
			return nil, err
		}
		e.Epoch = w.Epoch
	default:
		return nil, fmt.Errorf("mlog: unsupported entry version %d", hdr.V)
	}
	if w.Clock < 1 {
		return nil, errors.New("mlog: entry clock must be >= 1")
	}
	if w.Log == "" {
		return nil, errors.New("mlog: empty log id")
	}
	author, err := peer.Decode(w.Author)
	if err != nil {
		return nil, fmt.Errorf("mlog: bad author: %w", err)
	}
	pub, err := author.ExtractPublicKey()
	if err != nil {
		return nil, fmt.Errorf("mlog: author key: %w", err)
	}
	if e.Prev, err = parseCids(w.Prev, "prev", false); err != nil {
		return nil, err
	}
	e.CID = blockCID(raw)
	e.LogID = w.Log
	e.Clock = w.Clock
	e.Author = author
	e.Sig = w.Sig
	canon, err := encode(e, w.Sig)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(canon, raw) {
		return nil, errors.New("mlog: entry is not canonically encoded")
	}
	unsigned, err := encode(e, nil)
	if err != nil {
		return nil, err
	}
	if ok, err := pub.Verify(unsigned, w.Sig); err != nil || !ok {
		return nil, errors.New("mlog: bad signature")
	}
	return e, nil
}

func entryLess(a, b *Entry) bool {
	if a.Clock != b.Clock {
		return a.Clock < b.Clock
	}
	if a.Author != b.Author {
		return a.Author < b.Author
	}
	return a.CID.String() < b.CID.String()
}

func sortCids(cs []cid.Cid) []cid.Cid {
	out := append([]cid.Cid(nil), cs...)
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out
}

func keys(m map[cid.Cid]struct{}) []cid.Cid {
	out := make([]cid.Cid, 0, len(m))
	for c := range m {
		out = append(out, c)
	}
	return out
}
