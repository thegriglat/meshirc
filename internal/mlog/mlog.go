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
package mlog

import (
	"context"

	"github.com/ipfs/go-cid"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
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
type Log struct {
	// TODO: fields
}

// Open opens (or creates) the log logID. priv is the local node key used to
// sign appended entries.
func Open(logID string, bs BlockStore, st State, priv crypto.PrivKey) (*Log, error) {
	panic("TODO")
}

// ID returns the log id.
func (l *Log) ID() string { panic("TODO") }

// Heads returns the current heads (entries no known entry points at).
func (l *Log) Heads() []cid.Cid { panic("TODO") }

// Append creates, signs and stores a new entry whose Prev = current heads.
// It returns the entry and its raw block (so the caller can broadcast it
// without a bitswap round-trip). Heads become [entry].
func (l *Log) Append(ctx context.Context, body []byte) (*Entry, []byte, error) {
	panic("TODO")
}

// Ingest stores a raw block received from a peer and syncs from it
// (equivalent to Put + Sync([cid])).
func (l *Log) Ingest(ctx context.Context, raw []byte) ([]*Entry, error) {
	panic("TODO")
}

// Sync fetches and verifies all entries reachable from heads that are not
// yet known, marks them known, updates the log heads, and returns the newly
// learned entries sorted by (Clock, Author, CID). Invalid entries (bad
// signature, wrong log id, oversized) are skipped and not walked through.
// Fetch errors (ctx timeout etc.) abort the walk; entries already verified
// are still returned and persisted so the next Sync resumes cheaply.
// maxDepth bounds the walk (0 = unlimited) so a fresh joiner can fetch only
// recent history.
func (l *Log) Sync(ctx context.Context, heads []cid.Cid, maxDepth int) ([]*Entry, error) {
	panic("TODO")
}

// Decode parses and verifies a raw entry block without touching any state.
func Decode(raw []byte) (*Entry, error) {
	panic("TODO")
}
