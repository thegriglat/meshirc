// Package mlog implements an append-only, signed Merkle-DAG log stored as
// raw IPFS blocks (in the spirit of OrbitDB's ipfs-log, much simpler).
//
// Each channel has one log. An entry points at the heads its author knew
// (Prev), carries a Lamport clock, an opaque body (already encrypted by the
// caller) and the author's signature. Entries are never edited or deleted.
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
type State interface {
	IsKnown(logID string, c cid.Cid) (bool, error)
	MarkKnown(logID string, c cid.Cid, clock uint64) error
	Heads(logID string) ([]cid.Cid, error)
	SetHeads(logID string, heads []cid.Cid) error
}

// Entry is a decoded, verified log entry.
type Entry struct {
	CID    cid.Cid
	LogID  string
	Prev   []cid.Cid
	Clock  uint64 // 1 + max(clock of Prev), 1 for the first entry
	Author peer.ID
	Body   []byte // opaque to mlog
	Sig    []byte
}

// Wire format: the block bytes are the JSON encoding of
//
//	{"v":1,"log":<logID>,"prev":[<cid strings, sorted>],"clock":N,
//	 "author":<peer ID string>,"body":<base64 std>,"sig":<base64 std>}
//
// The signature covers the same JSON with "sig" set to "". Verification uses
// the public key extracted from the author peer ID (Ed25519 IDs embed it).
// Entries whose log field differs from the Log's ID are rejected.
// MaxEntrySize = 256 KiB; larger blocks are rejected.
const MaxEntrySize = 256 << 10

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
	// Recover pending entries first: an unknown head that becomes our Prev
	// must be recorded in the frontier so it never turns into a head again.
	if err := l.ensureFrontier(ctx); err != nil {
		return nil, nil, err
	}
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
		Body:   append([]byte{}, body...),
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

// Ingest stores a raw block received from a peer and syncs from it
// (equivalent to Put + Sync([cid])).
//
// Unlike an explicit Sync(…, 0) it does not retry older history holes (see
// Sync), so a broadcast entry is never delayed by unrelated missing blocks.
// It does redeliver pending entries (see Sync).
func (l *Log) Ingest(ctx context.Context, raw []byte) ([]*Entry, error) {
	if len(raw) > MaxEntrySize {
		return nil, fmt.Errorf("mlog: entry too large (%d > %d bytes)", len(raw), MaxEntrySize)
	}
	c, err := l.bs.Put(ctx, raw)
	if err != nil {
		return nil, fmt.Errorf("mlog: put: %w", err)
	}
	return l.sync(ctx, []cid.Cid{c}, 0, false)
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

	learned, err := l.commit(found, newBad)
	if err == nil {
		err = walkErr
	}
	sort.Slice(learned, func(i, j int) bool { return entryLess(learned[i], learned[j]) })
	return learned, err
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
// stored locally and valid; the latter (and unknown heads, even if not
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

// --- wire format ---

// wireEntry fixes the JSON field order; []byte fields encode as base64 std.
type wireEntry struct {
	V      int      `json:"v"`
	Log    string   `json:"log"`
	Prev   []string `json:"prev"`
	Clock  uint64   `json:"clock"`
	Author string   `json:"author"`
	Body   []byte   `json:"body"`
	Sig    []byte   `json:"sig"`
}

// encode returns the canonical block bytes of e with the given signature
// (nil = the unsigned form that is signed).
func encode(e *Entry, sig []byte) ([]byte, error) {
	prev := make([]string, len(e.Prev))
	for i, p := range e.Prev {
		prev[i] = p.String()
	}
	sort.Strings(prev)
	body := e.Body
	if body == nil {
		body = []byte{}
	}
	if sig == nil {
		sig = []byte{}
	}
	w := wireEntry{V: 1, Log: e.LogID, Prev: prev, Clock: e.Clock, Author: e.Author.String(), Body: body, Sig: sig}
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

// Decode parses and verifies a raw entry block without touching any state.
//
// Besides the documented checks it requires the block to be in canonical
// form (byte-identical to what Append produces), so one signed entry cannot
// be re-encoded into blocks with different CIDs.
func Decode(raw []byte) (*Entry, error) {
	if len(raw) > MaxEntrySize {
		return nil, fmt.Errorf("mlog: entry too large (%d > %d bytes)", len(raw), MaxEntrySize)
	}
	var w wireEntry
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&w); err != nil {
		return nil, fmt.Errorf("mlog: parse entry: %w", err)
	}
	if w.V != 1 {
		return nil, fmt.Errorf("mlog: unsupported entry version %d", w.V)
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
	prev := make([]cid.Cid, len(w.Prev))
	for i, s := range w.Prev {
		c, err := cid.Decode(s)
		if err != nil {
			return nil, fmt.Errorf("mlog: bad prev %q: %w", s, err)
		}
		if i > 0 && s <= w.Prev[i-1] {
			return nil, errors.New("mlog: prev not sorted or has duplicates")
		}
		prev[i] = c
	}
	body := w.Body
	if body == nil {
		body = []byte{}
	}
	e := &Entry{
		CID:    blockCID(raw),
		LogID:  w.Log,
		Prev:   prev,
		Clock:  w.Clock,
		Author: author,
		Body:   body,
		Sig:    w.Sig,
	}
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
