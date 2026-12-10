package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/thegriglat/meshirc/internal/model"
)

func TestDrops(t *testing.T) {
	s, _ := openTemp(t)
	c := newCID(t)
	a, b := peer.ID("author-a"), peer.ID("author-b")
	if ok, err := s.IsDropped("log", c, a); err != nil || ok {
		t.Fatalf("empty: %v %v", ok, err)
	}
	must(t, s.AddDrop("log", c, a))
	must(t, s.AddDrop("log", c, a)) // idempotent
	if ok, _ := s.IsDropped("log", c, a); !ok {
		t.Fatal("drop not recorded")
	}
	if ok, _ := s.IsDropped("log", c, b); ok {
		t.Fatal("drop applies to another author")
	}
	if ok, _ := s.IsDropped("other", c, a); ok {
		t.Fatal("drop applies to another log")
	}
}

func TestHideMessage(t *testing.T) {
	s, _ := openTemp(t)
	f := &model.FileRef{CID: "bafyfile", Name: "x.txt", Size: 3}
	m := model.Message{ID: "m1", Buffer: "#c", Author: "pa", Nick: "a", Kind: model.KindFile,
		File: f, TS: base, Clock: 3}
	if _, err := s.AddMessage(m); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.HideMessage("m1", "pb"); err != nil || ok {
		t.Fatalf("other author hid it: %v %v", ok, err)
	}
	old, ok, err := s.HideMessage("m1", "pa")
	if err != nil || !ok || old.File == nil || old.File.CID != "bafyfile" {
		t.Fatalf("hide: %+v %v %v", old, ok, err)
	}
	got, err := s.Message("m1")
	if err != nil || got.Kind != model.KindDeleted || got.Text != "" || got.File != nil ||
		got.Nick != "a" || got.Clock != 3 || !got.TS.Equal(base) {
		t.Fatalf("placeholder: %+v %v", got, err)
	}
	if _, ok, _ := s.HideMessage("m1", "pa"); ok {
		t.Fatal("hidden twice")
	}
	if _, err := s.FindFile("#c", "bafyfile"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted file still found: %v", err)
	}
	if _, err := s.Message("nope"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if a, _ := s.ChannelAuthors("#c"); !slices.Equal(a, []string{"pa"}) {
		t.Fatalf("authors %v", a)
	}
}

func TestEpochs(t *testing.T) {
	s, path := openTemp(t)
	if _, err := s.AddEpochKey("log", EpochKey{Epoch: 0, Secret: "x"}); err == nil {
		t.Fatal("epoch 0 stored")
	}
	for _, k := range []EpochKey{{1, "s1b", 0}, {1, "s1a", 5}, {2, "s2", 0}} {
		if added, err := s.AddEpochKey("log", k); err != nil || !added {
			t.Fatalf("add %v: %v %v", k, added, err)
		}
	}
	if added, _ := s.AddEpochKey("log", EpochKey{1, "s1a", 0}); added {
		t.Fatal("duplicate added")
	}
	if added, _ := s.AddEpochKey("log", EpochKey{2, "s2", 9}); !added {
		t.Fatal("rekey clock not filled in")
	}
	must(t, s.AddEpochMembers("log", 1, "p1", "p2", "p1"))
	if ok, _ := s.IsEpochMember("log", 1, "p2"); !ok {
		t.Fatal("member missing")
	}
	if ok, _ := s.IsEpochMember("log", 2, "p2"); ok {
		t.Fatal("member of the wrong epoch")
	}
	must(t, s.AddUndecrypted("log", "c1", 3))
	must(t, s.AddUndecrypted("log", "c2", 3))
	must(t, s.AddUndecrypted("log", "c3", 4))
	must(t, s.Close())

	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	keys, err := s2.EpochKeys("log")
	want := []EpochKey{{1, "s1a", 5}, {1, "s1b", 0}, {2, "s2", 9}}
	if err != nil || !slices.Equal(keys, want) {
		t.Fatalf("keys %v, %v", keys, err)
	}
	if m, _ := s2.EpochMembers("log", 1); !slices.Equal(m, []string{"p1", "p2"}) {
		t.Fatalf("members %v", m)
	}
	if got, _ := s2.TakeUndecrypted("log", 3); !slices.Equal(got, []string{"c1", "c2"}) {
		t.Fatalf("undecrypted %v", got)
	}
	if got, _ := s2.TakeUndecrypted("log", 3); len(got) != 0 {
		t.Fatalf("taken twice: %v", got)
	}
	if got, _ := s2.TakeUndecrypted("log", 4); !slices.Equal(got, []string{"c3"}) {
		t.Fatalf("epoch 4: %v", got)
	}
}

// TestMigrateFromV3 opens a database of the previous schema (before
// tombstones and epochs) with data in it.
func TestMigrateFromV3(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v3.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:3] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`PRAGMA user_version = 3`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO channels(name, secret, joined_at) VALUES('#c', 'sec', 1);
		INSERT INTO messages(id, buffer, author, nick, kind, text, ts, clock)
		VALUES('m1', '#c', 'pa', 'a', 'text', 'hello', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if ch, _ := s.Channels(); len(ch) != 1 || ch[0].Secret != "sec" {
		t.Fatalf("channels %v", ch)
	}
	if keys, err := s.EpochKeys("log"); err != nil || len(keys) != 0 {
		t.Fatalf("epoch keys %v %v", keys, err)
	}
	if _, ok, err := s.HideMessage("m1", "pa"); err != nil || !ok {
		t.Fatalf("hide after migration: %v %v", ok, err)
	}
}
