// Package store is the local SQLite cache (modernc.org/sqlite, no cgo).
// The source of truth for channel history is the Merkle-DAG log in IPFS;
// this database can be deleted and rebuilt. It also persists settings,
// joined channels (with secrets), known peers/nicks and mlog.State. DMs
// are never stored (they live only in chat.Client memory).
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ipfs/go-cid"
	_ "modernc.org/sqlite" // registers the "sqlite" driver

	"github.com/thegriglat/meshirc/internal/mlog"
	"github.com/thegriglat/meshirc/internal/model"
)

var _ mlog.State = (*Store)(nil)

// ErrNotFound is returned by lookups (FindFile) that match nothing.
var ErrNotFound = errors.New("store: not found")

// DefaultMessageLimit is used by Messages when limit <= 0.
const DefaultMessageLimit = 200

// MinCIDPrefix is the shortest CID prefix FindFile accepts.
const MinCIDPrefix = 6

// migrations[i] upgrades the schema from user_version i to i+1.
// Never edit an already released entry; append new ones.
var migrations = []string{
	`
CREATE TABLE settings (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
CREATE TABLE channels (
	name      TEXT PRIMARY KEY,
	secret    TEXT NOT NULL DEFAULT '',
	joined_at INTEGER NOT NULL
);
CREATE TABLE messages (
	id        TEXT PRIMARY KEY,
	buffer    TEXT NOT NULL,
	author    TEXT NOT NULL,
	nick      TEXT NOT NULL,
	kind      TEXT NOT NULL,
	text      TEXT NOT NULL,
	file_json TEXT,
	file_cid  TEXT,
	ts        INTEGER NOT NULL,
	clock     INTEGER NOT NULL,
	mine      INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX messages_buffer_ts ON messages(buffer, ts, clock, id);
CREATE INDEX messages_file_cid ON messages(buffer, file_cid) WHERE file_cid IS NOT NULL;
CREATE TABLE nicks (
	peer_id TEXT PRIMARY KEY,
	nick    TEXT NOT NULL,
	nick_lc TEXT NOT NULL,
	ts      INTEGER NOT NULL
);
CREATE INDEX nicks_nick_lc ON nicks(nick_lc);
CREATE TABLE log_known (
	log_id TEXT NOT NULL,
	cid    TEXT NOT NULL,
	clock  INTEGER NOT NULL,
	PRIMARY KEY (log_id, cid)
) WITHOUT ROWID;
CREATE TABLE log_heads (
	log_id TEXT PRIMARY KEY,
	heads  TEXT NOT NULL
);
`,
	// 2: age recipients announced by peers (Body.Age).
	`
CREATE TABLE peer_age (
	peer_id   TEXT PRIMARY KEY,
	recipient TEXT NOT NULL,
	updated   INTEGER NOT NULL
);
`,
	// 3: messages are ordered by (clock, ts, id), see model.Cursor.
	`
DROP INDEX messages_buffer_ts;
CREATE INDEX messages_buffer_order ON messages(buffer, clock, ts, id);
`,
	// 4: tombstones (mlog drops) and key epochs. Existing channels stay at
	// epoch 0, whose key is channels.secret; nothing to convert.
	`
CREATE TABLE log_drops (
	log_id TEXT NOT NULL,
	target TEXT NOT NULL,
	author TEXT NOT NULL,
	PRIMARY KEY (log_id, target, author)
) WITHOUT ROWID;
CREATE TABLE epoch_keys (
	log_id      TEXT NOT NULL,
	epoch       INTEGER NOT NULL,
	secret      TEXT NOT NULL,
	rekey_clock INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (log_id, epoch, secret)
) WITHOUT ROWID;
CREATE TABLE epoch_members (
	log_id  TEXT NOT NULL,
	epoch   INTEGER NOT NULL,
	peer_id TEXT NOT NULL,
	PRIMARY KEY (log_id, epoch, peer_id)
) WITHOUT ROWID;
CREATE TABLE undecrypted (
	log_id TEXT NOT NULL,
	cid    TEXT NOT NULL,
	epoch  INTEGER NOT NULL,
	PRIMARY KEY (log_id, cid)
) WITHOUT ROWID;
CREATE INDEX undecrypted_epoch ON undecrypted(log_id, epoch);
`,
	// 5: channel topics (model.KindTopic), see topic.go.
	migrationTopics,
	// 6: every nick a peer used (/whois, nick spoofing warnings), ignored
	// peers and per-buffer notify levels (peers2.go).
	`
CREATE TABLE nick_history (
	peer_id    TEXT NOT NULL,
	nick       TEXT NOT NULL,
	nick_lc    TEXT NOT NULL,
	first_seen INTEGER NOT NULL,
	last_seen  INTEGER NOT NULL,
	PRIMARY KEY (peer_id, nick_lc)
) WITHOUT ROWID;
CREATE INDEX nick_history_nick_lc ON nick_history(nick_lc);
INSERT INTO nick_history(peer_id, nick, nick_lc, first_seen, last_seen)
	SELECT peer_id, nick, nick_lc, ts, ts FROM nicks;
CREATE TABLE ignored (
	peer_id TEXT PRIMARY KEY,
	added   INTEGER NOT NULL
);
CREATE TABLE notify_levels (
	buffer TEXT PRIMARY KEY,
	level  TEXT NOT NULL
);
`,
	// 7: replies (model.Body.Reply): the ID of the answered message.
	`
ALTER TABLE messages ADD COLUMN reply TEXT NOT NULL DEFAULT '';
`,
	// 8: DMs are not kept on disk any more (they live only while the
	// program runs): drop the DM history older versions cached.
	`
DELETE FROM messages WHERE buffer LIKE '@%';
`,
}

// dmPurge is the user_version from which on no DM history is stored; a
// database upgraded across it is vacuumed so the deleted DMs do not linger
// in free pages.
const dmPurge = 8

// Store is safe for concurrent use.
type Store struct {
	db *sql.DB
}

// Open opens or creates the database at path (WAL mode, migrations applied).
func Open(path string) (*Store, error) {
	if strings.ContainsRune(path, '?') {
		return nil, fmt.Errorf("store: path must not contain '?': %q", path)
	}
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("store: create dir: %w", err)
		}
	}
	dsn := path +
		"?_pragma=busy_timeout(5000)" +
		"&_pragma=journal_mode(WAL)" +
		"&_pragma=foreign_keys(ON)" +
		"&_pragma=synchronous(NORMAL)" +
		"&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open: %w", err)
	}
	// One connection: SQLite serializes writers anyway, and a single
	// connection avoids SQLITE_BUSY between our own goroutines. Pragmas are
	// per-connection, so keep it alive forever.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	db.SetConnMaxIdleTime(0)

	s := &Store{db: db}
	from, err := s.migrate()
	if err != nil {
		db.Close()
		return nil, err
	}
	if from > 0 && from < dmPurge {
		if _, err := db.Exec(`VACUUM`); err != nil {
			db.Close()
			return nil, fmt.Errorf("store: vacuum: %w", err)
		}
	}
	return s, nil
}

// migrate upgrades the schema; returns the user_version it started from.
func (s *Store) migrate() (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, fmt.Errorf("store: migrate: %w", err)
	}
	defer tx.Rollback()
	var v int
	if err := tx.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return 0, fmt.Errorf("store: read user_version: %w", err)
	}
	if v > len(migrations) {
		return 0, fmt.Errorf("store: database schema version %d is newer than supported %d", v, len(migrations))
	}
	if v == len(migrations) {
		return v, nil
	}
	for i := v; i < len(migrations); i++ {
		if _, err := tx.Exec(migrations[i]); err != nil {
			return 0, fmt.Errorf("store: migration %d: %w", i+1, err)
		}
	}
	if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, len(migrations))); err != nil {
		return 0, fmt.Errorf("store: set user_version: %w", err)
	}
	return v, tx.Commit()
}

func (s *Store) Close() error { return s.db.Close() }

func toNanos(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixNano()
}

func fromNanos(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n).UTC()
}

// --- settings (key/value) ---

func (s *Store) Setting(key string) (string, error) { // "" if unset
	var v string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO settings(key, value) VALUES(?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// --- channels ---

func (s *Store) SaveChannel(c model.Channel) error { // upsert by Name
	_, err := s.db.Exec(`INSERT INTO channels(name, secret, joined_at) VALUES(?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET secret = excluded.secret, joined_at = excluded.joined_at`,
		c.Name, c.Secret, toNanos(c.JoinedAt))
	return err
}

func (s *Store) DeleteChannel(name string) error {
	_, err := s.db.Exec(`DELETE FROM channels WHERE name = ?`, name)
	return err
}

func (s *Store) Channels() ([]model.Channel, error) { // ordered by JoinedAt
	rows, err := s.db.Query(`SELECT name, secret, joined_at FROM channels ORDER BY joined_at, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Channel
	for rows.Next() {
		var c model.Channel
		var ts int64
		if err := rows.Scan(&c.Name, &c.Secret, &ts); err != nil {
			return nil, err
		}
		c.JoinedAt = fromNanos(ts)
		out = append(out, c)
	}
	return out, rows.Err()
}

// --- messages ---

const msgCols = `id, buffer, author, nick, kind, text, file_json, ts, clock, mine, reply`

type scanner interface{ Scan(dest ...any) error }

func scanMessage(r scanner) (model.Message, error) {
	var (
		m        model.Message
		fileJSON sql.NullString
		ts       int64
		clock    int64
		mine     bool
	)
	if err := r.Scan(&m.ID, &m.Buffer, &m.Author, &m.Nick, &m.Kind, &m.Text, &fileJSON, &ts, &clock, &mine, &m.Reply); err != nil {
		return m, err
	}
	if fileJSON.Valid {
		var f model.FileRef
		if err := json.Unmarshal([]byte(fileJSON.String), &f); err != nil {
			return m, fmt.Errorf("store: message %s: bad file_json: %w", m.ID, err)
		}
		m.File = &f
	}
	m.TS = fromNanos(ts)
	m.Clock = uint64(clock)
	m.Mine = mine
	return m, nil
}

// AddMessage inserts m; returns false (no error) if m.ID already exists.
func (s *Store) AddMessage(m model.Message) (bool, error) {
	var fileJSON, fileCID any
	if m.File != nil {
		b, err := json.Marshal(m.File)
		if err != nil {
			return false, err
		}
		fileJSON = string(b)
		fileCID = m.File.CID
	}
	res, err := s.db.Exec(`INSERT INTO messages(`+msgCols+`, file_cid)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO NOTHING`,
		m.ID, m.Buffer, m.Author, m.Nick, m.Kind, m.Text, fileJSON,
		toNanos(m.TS), int64(m.Clock), m.Mine, m.Reply, fileCID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// Messages returns up to limit messages of buffer ordered oldest→newest by
// (Clock, TS, ID) (see model.Cursor). If before is non-zero only messages
// sorting strictly before it are considered (for scrollback paging); the
// newest ones win. limit <= 0 means DefaultMessageLimit.
func (s *Store) Messages(buffer string, limit int, before model.Cursor) ([]model.Message, error) {
	if limit <= 0 {
		limit = DefaultMessageLimit
	}
	var (
		rows *sql.Rows
		err  error
	)
	if before.IsZero() {
		rows, err = s.db.Query(`SELECT `+msgCols+` FROM messages WHERE buffer = ?
			ORDER BY clock DESC, ts DESC, id DESC LIMIT ?`, buffer, limit)
	} else {
		rows, err = s.db.Query(`SELECT `+msgCols+` FROM messages WHERE buffer = ?
			AND (clock, ts, id) < (?, ?, ?)
			ORDER BY clock DESC, ts DESC, id DESC LIMIT ?`,
			buffer, int64(before.Clock), toNanos(before.TS), before.ID, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.Reverse(out)
	if err := s.fillQuotes(buffer, out); err != nil {
		return nil, err
	}
	return out, nil
}

// Quote returns what a reply shows of message id of buffer; ok is false if
// it is not cached.
func (s *Store) Quote(buffer, id string) (q model.Quote, ok bool, err error) {
	err = s.db.QueryRow(`SELECT author, nick, kind, text FROM messages WHERE buffer = ? AND id = ?`,
		buffer, id).Scan(&q.Author, &q.Nick, &q.Kind, &q.Text)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Quote{}, false, nil
	}
	return q, err == nil, err
}

// fillQuotes sets Quote of the replies in msgs (all of buffer) whose
// answered message is cached.
func (s *Store) fillQuotes(buffer string, msgs []model.Message) error {
	for i := range msgs {
		m := &msgs[i]
		if m.Reply == "" {
			continue
		}
		q, ok, err := s.Quote(buffer, m.Reply)
		if err != nil {
			return err
		}
		if ok {
			m.Quote = &q
		}
	}
	return nil
}

// FindFile returns the newest message in buffer whose file CID equals cid or
// starts with prefix cid (len ≥ 6). Ambiguous prefix = error.
// No match returns ErrNotFound.
func (s *Store) FindFile(buffer, cidOrPrefix string) (model.Message, error) {
	const newest = ` ORDER BY clock DESC, ts DESC, id DESC LIMIT 1`
	if cidOrPrefix == "" {
		return model.Message{}, fmt.Errorf("store: empty file CID")
	}
	// Exact match wins regardless of length.
	m, err := scanMessage(s.db.QueryRow(`SELECT `+msgCols+` FROM messages
		WHERE buffer = ? AND kind = ? AND file_cid = ?`+newest,
		buffer, model.KindFile, cidOrPrefix))
	if err == nil {
		return m, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return model.Message{}, err
	}
	if len(cidOrPrefix) < MinCIDPrefix {
		return model.Message{}, fmt.Errorf("store: file CID prefix %q too short (min %d chars)", cidOrPrefix, MinCIDPrefix)
	}
	const prefixWhere = ` WHERE buffer = ? AND kind = ? AND substr(file_cid, 1, ?) = ?`
	args := []any{buffer, model.KindFile, len(cidOrPrefix), cidOrPrefix}
	var distinct int
	if err := s.db.QueryRow(`SELECT COUNT(DISTINCT file_cid) FROM messages`+prefixWhere, args...).Scan(&distinct); err != nil {
		return model.Message{}, err
	}
	switch {
	case distinct == 0:
		return model.Message{}, ErrNotFound
	case distinct > 1:
		return model.Message{}, fmt.Errorf("store: file CID prefix %q is ambiguous (%d files)", cidOrPrefix, distinct)
	}
	return scanMessage(s.db.QueryRow(`SELECT `+msgCols+` FROM messages`+prefixWhere+newest, args...))
}

// Files returns the file messages of buffer ("" = all buffers), oldest
// first: by buffer when listing all, then by (Clock, TS, ID). Deleted
// messages are not files any more (HideMessage clears their file_cid).
func (s *Store) Files(buffer string) ([]model.Message, error) {
	q := `SELECT ` + msgCols + ` FROM messages WHERE file_cid IS NOT NULL AND kind = ?`
	args := []any{model.KindFile}
	if buffer != "" {
		q += ` AND buffer = ?`
		args = append(args, buffer)
	}
	q += ` ORDER BY buffer, clock, ts, id`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// --- peers / nicks ---

// SeenNick records that peerID used nick at ts (keeps the newest per peer).
func (s *Store) SeenNick(peerID, nick string, ts time.Time) error {
	_, err := s.db.Exec(`INSERT INTO nicks(peer_id, nick, nick_lc, ts) VALUES(?, ?, ?, ?)
		ON CONFLICT(peer_id) DO UPDATE SET nick = excluded.nick, nick_lc = excluded.nick_lc, ts = excluded.ts
		WHERE excluded.ts >= nicks.ts`,
		peerID, nick, strings.ToLower(nick), toNanos(ts))
	return err
}

// NickOf returns the last known nick of a peer ("" if unknown).
func (s *Store) NickOf(peerID string) (string, error) {
	var n string
	err := s.db.QueryRow(`SELECT nick FROM nicks WHERE peer_id = ?`, peerID).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return n, err
}

// PeersByNick returns peer IDs whose last known nick equals nick
// (case-insensitive), newest first.
func (s *Store) PeersByNick(nick string) ([]string, error) {
	rows, err := s.db.Query(`SELECT peer_id FROM nicks WHERE nick_lc = ? ORDER BY ts DESC, peer_id`,
		strings.ToLower(nick))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Nicks returns the last known nick of every peer (peer ID → nick), used to
// warm in-memory caches at startup.
func (s *Store) Nicks() (map[string]string, error) {
	rows, err := s.db.Query(`SELECT peer_id, nick FROM nicks`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var p, n string
		if err := rows.Scan(&p, &n); err != nil {
			return nil, err
		}
		out[p] = n
	}
	return out, rows.Err()
}

// SetPeerAge records the age recipient a peer announced (Body.Age).
// Keeps the most recent value.
func (s *Store) SetPeerAge(peerID, recipient string) error {
	_, err := s.db.Exec(`INSERT INTO peer_age(peer_id, recipient, updated) VALUES(?, ?, ?)
		ON CONFLICT(peer_id) DO UPDATE SET recipient = excluded.recipient, updated = excluded.updated`,
		peerID, recipient, time.Now().UnixNano())
	return err
}

// PeerAge returns the last known age recipient of a peer ("" if unknown).
func (s *Store) PeerAge(peerID string) (string, error) {
	var r string
	err := s.db.QueryRow(`SELECT recipient FROM peer_age WHERE peer_id = ?`, peerID).Scan(&r)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return r, err
}

// --- mlog.State ---

func (s *Store) IsKnown(logID string, c cid.Cid) (bool, error) {
	var one int
	err := s.db.QueryRow(`SELECT 1 FROM log_known WHERE log_id = ? AND cid = ?`, logID, c.String()).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (s *Store) MarkKnown(logID string, c cid.Cid, clock uint64) error {
	_, err := s.db.Exec(`INSERT INTO log_known(log_id, cid, clock) VALUES(?, ?, ?)
		ON CONFLICT(log_id, cid) DO NOTHING`, logID, c.String(), int64(clock))
	return err
}

// Heads returns the stored heads of logID sorted by CID string (nil if none).
func (s *Store) Heads(logID string) ([]cid.Cid, error) {
	var raw string
	err := s.db.QueryRow(`SELECT heads FROM log_heads WHERE log_id = ?`, logID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var strs []string
	if err := json.Unmarshal([]byte(raw), &strs); err != nil {
		return nil, fmt.Errorf("store: log %s: bad heads: %w", logID, err)
	}
	if len(strs) == 0 {
		return nil, nil
	}
	out := make([]cid.Cid, 0, len(strs))
	for _, str := range strs {
		c, err := cid.Decode(str)
		if err != nil {
			return nil, fmt.Errorf("store: log %s: bad head %q: %w", logID, str, err)
		}
		out = append(out, c)
	}
	return out, nil
}

// SetHeads replaces the heads of logID (stored sorted, deduplicated).
func (s *Store) SetHeads(logID string, heads []cid.Cid) error {
	strs := make([]string, 0, len(heads))
	for _, c := range heads {
		strs = append(strs, c.String())
	}
	slices.Sort(strs)
	strs = slices.Compact(strs)
	b, err := json.Marshal(strs)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO log_heads(log_id, heads) VALUES(?, ?)
		ON CONFLICT(log_id) DO UPDATE SET heads = excluded.heads`, logID, string(b))
	return err
}
