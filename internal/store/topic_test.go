package store

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/thegriglat/meshirc/internal/model"
)

func topicMsg(id string, clock uint64, ts time.Time, text string) model.Message {
	return model.Message{ID: id, Buffer: "#c", Author: "pa", Nick: "alice", Kind: model.KindTopic,
		Text: text, TS: ts, Clock: clock}
}

func TestTopicNewestWins(t *testing.T) {
	s, _ := openTemp(t)
	if _, ok, err := s.Topic("#c"); err != nil || ok {
		t.Fatalf("empty: %v %v", ok, err)
	}
	t0 := time.Unix(1000, 0).UTC()
	steps := []struct {
		m       model.Message
		changed bool
		want    string
	}{
		{topicMsg("b", 5, t0, "five"), true, "five"},
		{topicMsg("a", 3, t0.Add(time.Hour), "three"), false, "five"}, // older clock, later wall clock
		{topicMsg("c", 5, t0, "five-c"), true, "five-c"},              // same clock and ts: id breaks the tie
		{topicMsg("a", 5, t0, "five-a"), false, "five-c"},
		{topicMsg("d", 7, t0.Add(-time.Hour), ""), true, ""}, // cleared
		{topicMsg("d", 7, t0.Add(-time.Hour), ""), false, ""},
	}
	for i, st := range steps {
		changed, err := s.SetTopic(st.m)
		if err != nil || changed != st.changed {
			t.Fatalf("step %d: changed %v err %v, want %v", i, changed, err, st.changed)
		}
		got, ok, err := s.Topic("#c")
		if err != nil || !ok || got.Text != st.want {
			t.Fatalf("step %d: topic %+v %v %v, want %q", i, got, ok, err, st.want)
		}
	}
	got, _, _ := s.Topic("#c")
	if got.ID != "d" || got.Clock != 7 || got.Nick != "alice" || got.Author != "pa" ||
		got.Kind != model.KindTopic || !got.TS.Equal(t0.Add(-time.Hour)) {
		t.Fatalf("topic fields %+v", got)
	}
	if _, ok, _ := s.Topic("#other"); ok {
		t.Fatal("topic leaked to another buffer")
	}
}

func TestRecomputeTopic(t *testing.T) {
	s, _ := openTemp(t)
	t0 := time.Unix(1000, 0).UTC()
	m1, m2 := topicMsg("m1", 1, t0, "one"), topicMsg("m2", 2, t0, "two")
	for _, m := range []model.Message{m1, m2} {
		if _, err := s.AddMessage(m); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SetTopic(m); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok, err := s.HideMessage("m2", "pa"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	got, ok, err := s.RecomputeTopic("#c")
	if err != nil || !ok || got.Text != "one" || got.ID != "m1" {
		t.Fatalf("after hiding m2: %+v %v %v", got, ok, err)
	}
	if cur, _, _ := s.Topic("#c"); cur.ID != "m1" {
		t.Fatalf("stored topic %+v", cur)
	}
	if _, _, err := s.HideMessage("m1", "pa"); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.RecomputeTopic("#c"); err != nil || ok {
		t.Fatalf("no topic left: %v %v", ok, err)
	}
	if _, ok, _ := s.Topic("#c"); ok {
		t.Fatal("topic row not removed")
	}
}

// TestMigrateFromV4 opens a database of the schema before topics.
func TestMigrateFromV4(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v4.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:4] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`PRAGMA user_version = 4`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO messages(id, buffer, author, nick, kind, text, ts, clock)
		VALUES('m1', '#c', 'pa', 'a', 'text', 'hello', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, ok, err := s.Topic("#c"); err != nil || ok {
		t.Fatalf("topic after migration: %v %v", ok, err)
	}
	if ch, err := s.SetTopic(topicMsg("t1", 2, time.Unix(5, 0), "hi")); err != nil || !ch {
		t.Fatalf("set topic after migration: %v %v", ch, err)
	}
	if msgs, _ := s.Messages("#c", 0, model.Cursor{}); len(msgs) != 1 {
		t.Fatalf("messages lost: %v", msgs)
	}
}
