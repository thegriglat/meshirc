package store

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func TestPeerAge(t *testing.T) {
	s, path := openTemp(t)
	if r, err := s.PeerAge("p1"); err != nil || r != "" {
		t.Fatalf("unknown = %q, %v", r, err)
	}
	must(t, s.SetPeerAge("p1", "age1first"))
	must(t, s.SetPeerAge("p2", "age1other"))
	must(t, s.SetPeerAge("p1", "age1second"))
	if r, _ := s.PeerAge("p1"); r != "age1second" {
		t.Fatalf("p1 = %q", r)
	}
	if r, _ := s.PeerAge("p2"); r != "age1other" {
		t.Fatalf("p2 = %q", r)
	}
	must(t, s.Close())
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if r, _ := s2.PeerAge("p1"); r != "age1second" {
		t.Fatalf("after reopen p1 = %q", r)
	}
}

func TestNicksMap(t *testing.T) {
	s, _ := openTemp(t)
	if m, err := s.Nicks(); err != nil || len(m) != 0 {
		t.Fatalf("empty = %v, %v", m, err)
	}
	must(t, s.SeenNick("p1", "Alice", base))
	must(t, s.SeenNick("p2", "bob", base))
	must(t, s.SeenNick("p1", "Al", base.Add(1)))
	m, err := s.Nicks()
	if err != nil || len(m) != 2 || m["p1"] != "Al" || m["p2"] != "bob" {
		t.Fatalf("Nicks = %v, %v", m, err)
	}
}

// TestMigrateFromV1 opens a database created with only migration 1 applied
// and checks that existing data survives and migration 2 is applied.
func TestMigrateFromV1(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v1.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(migrations[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version = 1`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO settings(key, value) VALUES('nick', 'old')`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v, _ := s.Setting("nick"); v != "old" {
		t.Fatalf("setting lost: %q", v)
	}
	must(t, s.SetPeerAge("p", "age1x"))
	if r, _ := s.PeerAge("p"); r != "age1x" {
		t.Fatalf("PeerAge = %q", r)
	}
	var v int
	s.db.QueryRow(`PRAGMA user_version`).Scan(&v)
	if v != len(migrations) || v < 3 {
		t.Fatalf("user_version = %d, migrations = %d", v, len(migrations))
	}
	var idx int
	s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'messages_buffer_order'`).Scan(&idx)
	if idx != 1 {
		t.Fatal("migration 3: order index missing")
	}
}
