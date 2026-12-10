package store

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

// --- nick history ---

// NickNote is what NoteNick learned about a (peer, nick) sighting.
type NickNote struct {
	// Prev is the peer's last known nick before this sighting ("" if the
	// peer was unknown).
	Prev string
	// Changed: the sighting is at least as new as the stored nick and the
	// nick differs from Prev (a rename, not an old message from history).
	Changed bool
	// NewForPeer: the peer had never used this nick (case-insensitive).
	NewForPeer bool
	// Others are the other peers that have used this nick
	// (case-insensitive), most recently seen first. Only filled when
	// NewForPeer.
	Others []string
}

// NoteNick records that peerID used nick at ts: like SeenNick (the newest
// nick per peer) plus the per-peer nick history, and reports what changed.
func (s *Store) NoteNick(peerID, nick string, ts time.Time) (NickNote, error) {
	var note NickNote
	lc := strings.ToLower(nick)
	n := toNanos(ts)
	tx, err := s.db.Begin()
	if err != nil {
		return note, err
	}
	defer tx.Rollback()

	var prevTS int64
	err = tx.QueryRow(`SELECT nick, ts FROM nicks WHERE peer_id = ?`, peerID).Scan(&note.Prev, &prevTS)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return note, err
	}
	note.Changed = note.Prev != "" && note.Prev != nick && n >= prevTS
	var one int
	err = tx.QueryRow(`SELECT 1 FROM nick_history WHERE peer_id = ? AND nick_lc = ?`, peerID, lc).Scan(&one)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		note.NewForPeer = true
	case err != nil:
		return note, err
	}
	if note.NewForPeer {
		rows, err := tx.Query(`SELECT peer_id FROM nick_history WHERE nick_lc = ? AND peer_id <> ?
			ORDER BY last_seen DESC, peer_id`, lc, peerID)
		if err != nil {
			return note, err
		}
		for rows.Next() {
			var p string
			if err := rows.Scan(&p); err != nil {
				rows.Close()
				return note, err
			}
			note.Others = append(note.Others, p)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return note, err
		}
	}
	if _, err := tx.Exec(`INSERT INTO nicks(peer_id, nick, nick_lc, ts) VALUES(?, ?, ?, ?)
		ON CONFLICT(peer_id) DO UPDATE SET nick = excluded.nick, nick_lc = excluded.nick_lc, ts = excluded.ts
		WHERE excluded.ts >= nicks.ts`, peerID, nick, lc, n); err != nil {
		return note, err
	}
	if _, err := tx.Exec(`INSERT INTO nick_history(peer_id, nick, nick_lc, first_seen, last_seen) VALUES(?, ?, ?, ?, ?)
		ON CONFLICT(peer_id, nick_lc) DO UPDATE SET
			nick = CASE WHEN excluded.last_seen >= nick_history.last_seen THEN excluded.nick ELSE nick_history.nick END,
			first_seen = min(nick_history.first_seen, excluded.first_seen),
			last_seen = max(nick_history.last_seen, excluded.last_seen)`,
		peerID, nick, lc, n, n); err != nil {
		return note, err
	}
	return note, tx.Commit()
}

// NickUse is one nick a peer has used.
type NickUse struct {
	Nick      string
	FirstSeen time.Time
	LastSeen  time.Time
}

// NickHistory returns the nicks peerID has used, most recently seen first.
func (s *Store) NickHistory(peerID string) ([]NickUse, error) {
	rows, err := s.db.Query(`SELECT nick, first_seen, last_seen FROM nick_history WHERE peer_id = ?
		ORDER BY last_seen DESC, nick_lc`, peerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NickUse
	for rows.Next() {
		var u NickUse
		var f, l int64
		if err := rows.Scan(&u.Nick, &f, &l); err != nil {
			return nil, err
		}
		u.FirstSeen, u.LastSeen = fromNanos(f), fromNanos(l)
		out = append(out, u)
	}
	return out, rows.Err()
}

// PeersEverNamed returns the peers that have ever used nick
// (case-insensitive), most recently seen with it first.
func (s *Store) PeersEverNamed(nick string) ([]string, error) {
	return s.strings(`SELECT peer_id FROM nick_history WHERE nick_lc = ? ORDER BY last_seen DESC, peer_id`,
		strings.ToLower(nick))
}

// LastSeen returns when peerID was last seen writing (the newest message
// or nick sighting; zero if never).
func (s *Store) LastSeen(peerID string) (time.Time, error) {
	var n sql.NullInt64
	err := s.db.QueryRow(`SELECT max(
			coalesce((SELECT max(last_seen) FROM nick_history WHERE peer_id = ?1), 0),
			coalesce((SELECT max(ts) FROM messages WHERE author = ?1), 0))`, peerID).Scan(&n)
	if err != nil || !n.Valid {
		return time.Time{}, err
	}
	return fromNanos(n.Int64), nil
}

// AuthorBuffers returns the buffers (sorted) holding cached messages of
// author.
func (s *Store) AuthorBuffers(author string) ([]string, error) {
	return s.strings(`SELECT DISTINCT buffer FROM messages WHERE author = ? ORDER BY buffer`, author)
}

// --- ignored peers ---

// SetIgnored adds (on) or removes (off) peerID from the ignore list.
// Returns whether anything changed.
func (s *Store) SetIgnored(peerID string, on bool) (bool, error) {
	var res sql.Result
	var err error
	if on {
		res, err = s.db.Exec(`INSERT INTO ignored(peer_id, added) VALUES(?, ?) ON CONFLICT DO NOTHING`,
			peerID, time.Now().UnixNano())
	} else {
		res, err = s.db.Exec(`DELETE FROM ignored WHERE peer_id = ?`, peerID)
	}
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// Ignored returns the ignored peers in the order they were added.
func (s *Store) Ignored() ([]string, error) {
	return s.strings(`SELECT peer_id FROM ignored ORDER BY added, peer_id`)
}

// --- notify levels ---

// SetNotifyLevel stores the notify level of a buffer; level "" removes it
// (back to the default).
func (s *Store) SetNotifyLevel(buffer, level string) error {
	if level == "" {
		_, err := s.db.Exec(`DELETE FROM notify_levels WHERE buffer = ?`, buffer)
		return err
	}
	_, err := s.db.Exec(`INSERT INTO notify_levels(buffer, level) VALUES(?, ?)
		ON CONFLICT(buffer) DO UPDATE SET level = excluded.level`, buffer, level)
	return err
}

// NotifyLevels returns every stored notify level (buffer → level).
func (s *Store) NotifyLevels() (map[string]string, error) {
	rows, err := s.db.Query(`SELECT buffer, level FROM notify_levels`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var b, l string
		if err := rows.Scan(&b, &l); err != nil {
			return nil, err
		}
		out[b] = l
	}
	return out, rows.Err()
}
