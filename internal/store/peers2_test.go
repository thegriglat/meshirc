package store

import (
	"database/sql"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/thegriglat/meshirc/internal/model"
)

func TestNoteNick(t *testing.T) {
	s, _ := openTemp(t)
	n, err := s.NoteNick("pa", "alice", base)
	if err != nil || n.Prev != "" || n.Changed || !n.NewForPeer || len(n.Others) != 0 {
		t.Fatalf("first = %+v, %v", n, err)
	}
	// same nick again: nothing new
	if n, _ = s.NoteNick("pa", "alice", base.Add(time.Second)); n.Prev != "alice" || n.Changed || n.NewForPeer {
		t.Fatalf("repeat = %+v", n)
	}
	// another key takes the nick (different case)
	n, _ = s.NoteNick("pb", "Alice", base.Add(2*time.Second))
	if !n.NewForPeer || !slices.Equal(n.Others, []string{"pa"}) {
		t.Fatalf("spoof = %+v", n)
	}
	if n, _ = s.NoteNick("pb", "alice", base.Add(3*time.Second)); n.NewForPeer || n.Others != nil {
		t.Fatalf("second spoof sighting = %+v", n)
	}
	// rename
	n, _ = s.NoteNick("pa", "bob", base.Add(4*time.Second))
	if n.Prev != "alice" || !n.Changed || !n.NewForPeer || n.Others != nil {
		t.Fatalf("rename = %+v", n)
	}
	// an old message with the old nick is no rename
	if n, _ = s.NoteNick("pa", "alice", base); n.Changed || n.Prev != "bob" {
		t.Fatalf("old message = %+v", n)
	}
	if cur, _ := s.NickOf("pa"); cur != "bob" {
		t.Fatalf("NickOf = %q", cur)
	}
	h, err := s.NickHistory("pa")
	if err != nil || len(h) != 2 || h[0].Nick != "bob" || h[1].Nick != "alice" ||
		!h[1].FirstSeen.Equal(base) || !h[1].LastSeen.Equal(base.Add(time.Second)) {
		t.Fatalf("history = %+v, %v", h, err)
	}
	if p, _ := s.PeersEverNamed("ALICE"); !slices.Equal(p, []string{"pb", "pa"}) {
		t.Fatalf("PeersEverNamed = %v", p)
	}
	if ls, _ := s.LastSeen("pa"); !ls.Equal(base.Add(4 * time.Second)) {
		t.Fatalf("LastSeen = %v", ls)
	}
	if ls, _ := s.LastSeen("nobody"); !ls.IsZero() {
		t.Fatalf("LastSeen(nobody) = %v", ls)
	}
	if _, err := s.AddMessage(model.Message{ID: "m1", Buffer: "#x", Author: "pa", Nick: "bob", Kind: model.KindText, TS: base.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddMessage(model.Message{ID: "m2", Buffer: "@pa", Author: "pa", Nick: "bob", Kind: model.KindText, TS: base}); err != nil {
		t.Fatal(err)
	}
	if ls, _ := s.LastSeen("pa"); !ls.Equal(base.Add(time.Hour)) {
		t.Fatalf("LastSeen after message = %v", ls)
	}
	if b, _ := s.AuthorBuffers("pa"); !slices.Equal(b, []string{"#x", "@pa"}) {
		t.Fatalf("AuthorBuffers = %v", b)
	}
}

func TestIgnoredAndNotify(t *testing.T) {
	s, path := openTemp(t)
	if ch, err := s.SetIgnored("p1", true); err != nil || !ch {
		t.Fatalf("ignore = %v, %v", ch, err)
	}
	if ch, _ := s.SetIgnored("p1", true); ch {
		t.Fatal("ignored twice")
	}
	if _, err := s.SetIgnored("p2", true); err != nil {
		t.Fatal(err)
	}
	must(t, s.SetNotifyLevel("#a", "none"))
	must(t, s.SetNotifyLevel("@p", "mentions"))
	must(t, s.SetNotifyLevel("#a", "mentions"))
	must(t, s.SetNotifyLevel("#b", "all"))
	must(t, s.SetNotifyLevel("#b", ""))
	must(t, s.Close())

	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if ig, _ := s2.Ignored(); !slices.Equal(ig, []string{"p1", "p2"}) {
		t.Fatalf("Ignored = %v", ig)
	}
	if ch, _ := s2.SetIgnored("p1", false); !ch {
		t.Fatal("unignore did nothing")
	}
	if ch, _ := s2.SetIgnored("p1", false); ch {
		t.Fatal("unignored twice")
	}
	if ig, _ := s2.Ignored(); !slices.Equal(ig, []string{"p2"}) {
		t.Fatalf("Ignored = %v", ig)
	}
	lv, err := s2.NotifyLevels()
	if err != nil || len(lv) != 2 || lv["#a"] != "mentions" || lv["@p"] != "mentions" {
		t.Fatalf("NotifyLevels = %v, %v", lv, err)
	}
}

// TestMigrateNickHistory: the nick history starts with the known nicks.
func TestMigrateNickHistory(t *testing.T) {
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
	if _, err := db.Exec(`INSERT INTO nicks(peer_id, nick, nick_lc, ts) VALUES('p', 'Old', 'old', 5)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if h, _ := s.NickHistory("p"); len(h) != 1 || h[0].Nick != "Old" {
		t.Fatalf("history = %+v", h)
	}
	if n, _ := s.NoteNick("q", "old", base); !slices.Equal(n.Others, []string{"p"}) {
		t.Fatalf("note = %+v", n)
	}
}
