// Package store is the local SQLite cache (modernc.org/sqlite, no cgo).
// The source of truth for channel history is the Merkle-DAG log in IPFS;
// this database can be deleted and rebuilt. It also persists settings,
// joined channels (with secrets), known peers/nicks and mlog.State.
package store

import (
	"time"

	"github.com/ipfs/go-cid"

	"github.com/thegriglat/meshirc/internal/mlog"
	"github.com/thegriglat/meshirc/internal/model"
)

var _ mlog.State = (*Store)(nil)

// Store is safe for concurrent use.
type Store struct {
	// TODO: fields
}

// Open opens or creates the database at path (WAL mode, migrations applied).
func Open(path string) (*Store, error) { panic("TODO") }
func (s *Store) Close() error         { panic("TODO") }

// --- settings (key/value) ---

func (s *Store) Setting(key string) (string, error)  { panic("TODO") } // "" if unset
func (s *Store) SetSetting(key, value string) error  { panic("TODO") }

// --- channels ---

func (s *Store) SaveChannel(c model.Channel) error    { panic("TODO") } // upsert by Name
func (s *Store) DeleteChannel(name string) error      { panic("TODO") }
func (s *Store) Channels() ([]model.Channel, error)   { panic("TODO") } // ordered by JoinedAt

// --- messages ---

// AddMessage inserts m; returns false (no error) if m.ID already exists.
func (s *Store) AddMessage(m model.Message) (bool, error) { panic("TODO") }

// Messages returns up to limit messages of buffer ordered oldest→newest,
// ordered by (TS, Clock, ID). If before is non-zero only messages with
// TS < before are considered (for scrollback paging); the newest ones win.
func (s *Store) Messages(buffer string, limit int, before time.Time) ([]model.Message, error) {
	panic("TODO")
}

// FindFile returns the newest message in buffer whose file CID equals cid or
// starts with prefix cid (len ≥ 6). Ambiguous prefix = error.
func (s *Store) FindFile(buffer, cidOrPrefix string) (model.Message, error) { panic("TODO") }

// --- peers / nicks ---

// SeenNick records that peerID used nick at ts (keeps the newest per peer).
func (s *Store) SeenNick(peerID, nick string, ts time.Time) error { panic("TODO") }

// NickOf returns the last known nick of a peer ("" if unknown).
func (s *Store) NickOf(peerID string) (string, error) { panic("TODO") }

// PeersByNick returns peer IDs whose last known nick equals nick
// (case-insensitive), newest first.
func (s *Store) PeersByNick(nick string) ([]string, error) { panic("TODO") }

// --- mlog.State ---

func (s *Store) IsKnown(logID string, c cid.Cid) (bool, error)         { panic("TODO") }
func (s *Store) MarkKnown(logID string, c cid.Cid, clock uint64) error { panic("TODO") }
func (s *Store) Heads(logID string) ([]cid.Cid, error)                 { panic("TODO") }
func (s *Store) SetHeads(logID string, heads []cid.Cid) error          { panic("TODO") }
