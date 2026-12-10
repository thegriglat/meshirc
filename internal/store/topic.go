package store

import (
	"database/sql"
	"errors"

	"github.com/thegriglat/meshirc/internal/model"
)

// migrationTopics keeps the current topic of every channel buffer: the
// newest (clock, ts, id) message of kind model.KindTopic. Topic messages
// are also cached in messages (the timeline shows who set what); this table
// answers "what is the topic now" without scanning, and is filled while the
// history is caught up in any order.
const migrationTopics = `
CREATE TABLE channel_topics (
	buffer TEXT PRIMARY KEY,
	id     TEXT NOT NULL,
	author TEXT NOT NULL,
	nick   TEXT NOT NULL,
	text   TEXT NOT NULL,
	ts     INTEGER NOT NULL,
	clock  INTEGER NOT NULL
);
`

// SetTopic makes m (a message of kind model.KindTopic; Text "" = topic
// cleared) the topic of m.Buffer if it sorts after the current one in
// model.Cursor order. It reports whether the topic changed.
func (s *Store) SetTopic(m model.Message) (bool, error) {
	res, err := s.db.Exec(`INSERT INTO channel_topics(buffer, id, author, nick, text, ts, clock)
		VALUES(?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(buffer) DO UPDATE SET id = excluded.id, author = excluded.author,
			nick = excluded.nick, text = excluded.text, ts = excluded.ts, clock = excluded.clock
		WHERE (excluded.clock, excluded.ts, excluded.id) > (channel_topics.clock, channel_topics.ts, channel_topics.id)`,
		m.Buffer, m.ID, m.Author, m.Nick, m.Text, toNanos(m.TS), int64(m.Clock))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// Topic returns the current topic of buffer as a message of kind
// model.KindTopic (Text "" = cleared); ok is false if no topic was ever
// set.
func (s *Store) Topic(buffer string) (m model.Message, ok bool, err error) {
	var ts, clock int64
	err = s.db.QueryRow(`SELECT id, author, nick, text, ts, clock FROM channel_topics WHERE buffer = ?`, buffer).
		Scan(&m.ID, &m.Author, &m.Nick, &m.Text, &ts, &clock)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Message{}, false, nil
	}
	if err != nil {
		return model.Message{}, false, err
	}
	m.Buffer, m.Kind, m.TS, m.Clock = buffer, model.KindTopic, fromNanos(ts), uint64(clock)
	return m, true, nil
}

// RecomputeTopic rebuilds the topic of buffer from the cached topic
// messages (after one of them was retracted) and returns it like Topic.
func (s *Store) RecomputeTopic(buffer string) (model.Message, bool, error) {
	m, err := scanMessage(s.db.QueryRow(`SELECT `+msgCols+` FROM messages
		WHERE buffer = ? AND kind = ? ORDER BY clock DESC, ts DESC, id DESC LIMIT 1`, buffer, model.KindTopic))
	if errors.Is(err, sql.ErrNoRows) {
		_, err := s.db.Exec(`DELETE FROM channel_topics WHERE buffer = ?`, buffer)
		return model.Message{}, false, err
	}
	if err != nil {
		return model.Message{}, false, err
	}
	if _, err := s.db.Exec(`INSERT OR REPLACE INTO channel_topics(buffer, id, author, nick, text, ts, clock)
		VALUES(?, ?, ?, ?, ?, ?, ?)`, m.Buffer, m.ID, m.Author, m.Nick, m.Text, toNanos(m.TS), int64(m.Clock)); err != nil {
		return model.Message{}, false, err
	}
	m.File, m.Mine = nil, false
	return m, true, nil
}
