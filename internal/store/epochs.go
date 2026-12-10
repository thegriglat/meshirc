package store

import (
	"database/sql"
	"errors"
	"fmt"

	"github.com/ipfs/go-cid"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/thegriglat/meshirc/internal/model"
)

// --- mlog.State: drops (tombstones) ---

// AddDrop implements mlog.State.
func (s *Store) AddDrop(logID string, target cid.Cid, author peer.ID) error {
	_, err := s.db.Exec(`INSERT INTO log_drops(log_id, target, author) VALUES(?, ?, ?)
		ON CONFLICT DO NOTHING`, logID, target.String(), author.String())
	return err
}

// IsDropped implements mlog.State.
func (s *Store) IsDropped(logID string, target cid.Cid, author peer.ID) (bool, error) {
	var one int
	err := s.db.QueryRow(`SELECT 1 FROM log_drops WHERE log_id = ? AND target = ? AND author = ?`,
		logID, target.String(), author.String()).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// --- deleted messages ---

// Message returns the cached message with the given ID (ErrNotFound if none).
func (s *Store) Message(id string) (model.Message, error) {
	m, err := scanMessage(s.db.QueryRow(`SELECT `+msgCols+` FROM messages WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return model.Message{}, ErrNotFound
	}
	return m, err
}

// HideMessage turns the message id written by author into a placeholder:
// kind model.KindDeleted, no text, no file; author, nick, time and clock are
// kept so the UI can show "message deleted" in its place. It returns the
// message as it was and true, or false if there is no such message by that
// author or it is already deleted.
func (s *Store) HideMessage(id, author string) (model.Message, bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return model.Message{}, false, err
	}
	defer tx.Rollback()
	m, err := scanMessage(tx.QueryRow(`SELECT `+msgCols+` FROM messages WHERE id = ? AND author = ?`, id, author))
	if errors.Is(err, sql.ErrNoRows) {
		return model.Message{}, false, nil
	}
	if err != nil {
		return model.Message{}, false, err
	}
	if m.Kind == model.KindDeleted {
		return model.Message{}, false, nil
	}
	if _, err := tx.Exec(`UPDATE messages SET kind = ?, text = '', file_json = NULL, file_cid = NULL
		WHERE id = ?`, model.KindDeleted, id); err != nil {
		return model.Message{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return model.Message{}, false, err
	}
	return m, true, nil
}

// ChannelAuthors returns the distinct authors of the cached messages of
// buffer.
func (s *Store) ChannelAuthors(buffer string) ([]string, error) {
	return s.strings(`SELECT DISTINCT author FROM messages WHERE buffer = ? ORDER BY author`, buffer)
}

// --- key epochs ---

// EpochKey is one channel key epoch. Epoch 0 is the channel secret itself
// (model.Channel.Secret) and is not stored here.
type EpochKey struct {
	Epoch  uint64
	Secret string
	// RekeyClock is the Lamport clock of the log entry that announced the
	// epoch (0 if unknown, e.g. the key came with an invite link).
	RekeyClock uint64
}

// maxEpoch keeps epochs within SQLite's signed integers.
const maxEpoch = 1 << 62

// AddEpochKey stores a key of an epoch of log logID. A log may hold several
// keys for one epoch (concurrent rekeys). Returns false if it was already
// stored; a known rekey clock replaces an unknown one.
func (s *Store) AddEpochKey(logID string, k EpochKey) (bool, error) {
	if k.Epoch == 0 || k.Epoch > maxEpoch || k.Secret == "" {
		return false, fmt.Errorf("store: bad epoch key (epoch %d)", k.Epoch)
	}
	res, err := s.db.Exec(`INSERT INTO epoch_keys(log_id, epoch, secret, rekey_clock) VALUES(?, ?, ?, ?)
		ON CONFLICT(log_id, epoch, secret) DO UPDATE SET rekey_clock = excluded.rekey_clock
		WHERE epoch_keys.rekey_clock = 0 AND excluded.rekey_clock != 0`,
		logID, int64(k.Epoch), k.Secret, int64(k.RekeyClock))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// EpochKeys returns the stored epoch keys of logID ordered by (Epoch, Secret).
func (s *Store) EpochKeys(logID string) ([]EpochKey, error) {
	rows, err := s.db.Query(`SELECT epoch, secret, rekey_clock FROM epoch_keys WHERE log_id = ?
		ORDER BY epoch, secret`, logID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EpochKey
	for rows.Next() {
		var k EpochKey
		var epoch, clock int64
		if err := rows.Scan(&epoch, &k.Secret, &clock); err != nil {
			return nil, err
		}
		k.Epoch, k.RekeyClock = uint64(epoch), uint64(clock)
		out = append(out, k)
	}
	return out, rows.Err()
}

// AddEpochMembers records peers known to hold the key of epoch (recipients
// of the rekey, or authors of messages sealed with it).
func (s *Store) AddEpochMembers(logID string, epoch uint64, peers ...string) error {
	if epoch > maxEpoch {
		return fmt.Errorf("store: bad epoch %d", epoch)
	}
	for _, p := range peers {
		if _, err := s.db.Exec(`INSERT INTO epoch_members(log_id, epoch, peer_id) VALUES(?, ?, ?)
			ON CONFLICT DO NOTHING`, logID, int64(epoch), p); err != nil {
			return err
		}
	}
	return nil
}

// EpochMembers returns the recorded members of an epoch, sorted.
func (s *Store) EpochMembers(logID string, epoch uint64) ([]string, error) {
	return s.strings(`SELECT peer_id FROM epoch_members WHERE log_id = ? AND epoch = ? ORDER BY peer_id`,
		logID, int64(epoch))
}

// IsEpochMember reports whether peer is a recorded member of epoch.
func (s *Store) IsEpochMember(logID string, epoch uint64, peerID string) (bool, error) {
	var one int
	err := s.db.QueryRow(`SELECT 1 FROM epoch_members WHERE log_id = ? AND epoch = ? AND peer_id = ?`,
		logID, int64(epoch), peerID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// AddUndecrypted remembers a log entry sealed with an epoch key not known
// yet, to be processed again once the key arrives.
func (s *Store) AddUndecrypted(logID, c string, epoch uint64) error {
	if epoch > maxEpoch {
		return fmt.Errorf("store: bad epoch %d", epoch)
	}
	_, err := s.db.Exec(`INSERT INTO undecrypted(log_id, cid, epoch) VALUES(?, ?, ?)
		ON CONFLICT DO NOTHING`, logID, c, int64(epoch))
	return err
}

// TakeUndecrypted removes and returns the entries remembered for epoch.
func (s *Store) TakeUndecrypted(logID string, epoch uint64) ([]string, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT cid FROM undecrypted WHERE log_id = ? AND epoch = ? ORDER BY cid`,
		logID, int64(epoch))
	if err != nil {
		return nil, err
	}
	var out []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`DELETE FROM undecrypted WHERE log_id = ? AND epoch = ?`, logID, int64(epoch)); err != nil {
		return nil, err
	}
	return out, tx.Commit()
}

func (s *Store) strings(query string, args ...any) ([]string, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
