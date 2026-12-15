package store

import (
	"crypto/rand"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ipfs/go-cid"
	mh "github.com/multiformats/go-multihash"

	"github.com/thegriglat/meshirc/internal/model"
)

func newCID(t testing.TB) cid.Cid {
	t.Helper()
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		t.Fatal(err)
	}
	h, err := mh.Sum(buf, mh.SHA2_256, -1)
	if err != nil {
		t.Fatal(err)
	}
	return cid.NewCidV1(cid.Raw, h)
}

func openTemp(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sub", "dir", "meshirc.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, path
}

var base = time.Date(2026, 1, 2, 3, 4, 5, 6, time.UTC)

func TestOpenPragmas(t *testing.T) {
	s, _ := openTemp(t)
	var mode string
	if err := s.db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(mode, "wal") {
		t.Fatalf("journal_mode = %q", mode)
	}
	var fk, busy, sync int
	s.db.QueryRow(`PRAGMA foreign_keys`).Scan(&fk)
	s.db.QueryRow(`PRAGMA busy_timeout`).Scan(&busy)
	s.db.QueryRow(`PRAGMA synchronous`).Scan(&sync)
	if fk != 1 || busy != 5000 || sync != 1 {
		t.Fatalf("foreign_keys=%d busy_timeout=%d synchronous=%d", fk, busy, sync)
	}
	var v int
	s.db.QueryRow(`PRAGMA user_version`).Scan(&v)
	if v != len(migrations) {
		t.Fatalf("user_version = %d", v)
	}
}

func TestReopen(t *testing.T) {
	s, path := openTemp(t)
	c := newCID(t)
	must(t, s.SetSetting("nick", "greg"))
	must(t, s.SaveChannel(model.Channel{Name: "#a", Secret: "x", JoinedAt: base}))
	if _, err := s.AddMessage(model.Message{ID: "m1", Buffer: "#a", Kind: model.KindText, Text: "hi", TS: base}); err != nil {
		t.Fatal(err)
	}
	must(t, s.SeenNick("p1", "Greg", base))
	must(t, s.MarkKnown("#a", c, 3))
	must(t, s.SetHeads("#a", []cid.Cid{c}))
	must(t, s.Close())

	s2, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s2.Close()
	if v, _ := s2.Setting("nick"); v != "greg" {
		t.Fatalf("setting = %q", v)
	}
	if ch, _ := s2.Channels(); len(ch) != 1 || ch[0].Secret != "x" {
		t.Fatalf("channels = %+v", ch)
	}
	if ms, _ := s2.Messages("#a", 0, model.Cursor{}); len(ms) != 1 || ms[0].Text != "hi" {
		t.Fatalf("messages = %+v", ms)
	}
	if n, _ := s2.NickOf("p1"); n != "Greg" {
		t.Fatalf("nick = %q", n)
	}
	if k, _ := s2.IsKnown("#a", c); !k {
		t.Fatal("known lost")
	}
	if h, _ := s2.Heads("#a"); len(h) != 1 || !h[0].Equals(c) {
		t.Fatalf("heads = %v", h)
	}
	var v int
	s2.db.QueryRow(`PRAGMA user_version`).Scan(&v)
	if v != len(migrations) {
		t.Fatalf("user_version = %d", v)
	}
}

// TestDropDMHistory: upgrading a database that cached DMs deletes them and
// keeps channel history.
func TestDropDMHistory(t *testing.T) {
	s, path := openTemp(t)
	for _, b := range []string{"#a", "@peer"} {
		if _, err := s.AddMessage(model.Message{ID: b, Buffer: b, Author: "p1", Kind: model.KindText, Text: "x", TS: base}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, dmPurge-1)); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if ms, _ := s2.Messages("@peer", 0, model.Cursor{}); len(ms) != 0 {
		t.Fatalf("DMs kept: %+v", ms)
	}
	if ms, _ := s2.Messages("#a", 0, model.Cursor{}); len(ms) != 1 {
		t.Fatalf("channel history: %+v", ms)
	}
}

func TestOpenNewerSchema(t *testing.T) {
	s, path := openTemp(t)
	if _, err := s.db.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, len(migrations)+1)); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := Open(path); err == nil {
		t.Fatal("expected error for newer schema")
	}
}

func TestSettings(t *testing.T) {
	s, _ := openTemp(t)
	v, err := s.Setting("missing")
	if err != nil || v != "" {
		t.Fatalf("missing = %q, %v", v, err)
	}
	must(t, s.SetSetting("k", "1"))
	must(t, s.SetSetting("k", "2"))
	if v, _ := s.Setting("k"); v != "2" {
		t.Fatalf("k = %q", v)
	}
}

func TestChannels(t *testing.T) {
	s, _ := openTemp(t)
	if ch, err := s.Channels(); err != nil || len(ch) != 0 {
		t.Fatalf("empty: %v %v", ch, err)
	}
	must(t, s.SaveChannel(model.Channel{Name: "#b", JoinedAt: base.Add(time.Hour)}))
	must(t, s.SaveChannel(model.Channel{Name: "#a", Secret: "s1", JoinedAt: base}))
	must(t, s.SaveChannel(model.Channel{Name: "#c", JoinedAt: base.Add(2 * time.Hour)}))
	// upsert
	must(t, s.SaveChannel(model.Channel{Name: "#a", Secret: "s2", JoinedAt: base}))
	must(t, s.DeleteChannel("#c"))
	must(t, s.DeleteChannel("#nope"))
	ch, err := s.Channels()
	if err != nil {
		t.Fatal(err)
	}
	want := []model.Channel{
		{Name: "#a", Secret: "s2", JoinedAt: base},
		{Name: "#b", JoinedAt: base.Add(time.Hour)},
	}
	if !slices.Equal(ch, want) {
		t.Fatalf("channels = %+v", ch)
	}
	if ch[0].JoinedAt.Location() != time.UTC {
		t.Fatal("not UTC")
	}
}

func TestAddMessageRoundTrip(t *testing.T) {
	s, _ := openTemp(t)
	fc := newCID(t).String()
	local := time.Date(2026, 5, 6, 7, 8, 9, 123456789, time.FixedZone("X", 3*3600))
	m := model.Message{
		ID: "id1", Buffer: "#a", Author: "peerA", Nick: "alice", Kind: model.KindFile,
		Text: "look", File: &model.FileRef{CID: fc, Name: "a.png", Size: 42, Mime: "image/png"},
		TS: local, Clock: 7, Mine: true,
	}
	ok, err := s.AddMessage(m)
	if err != nil || !ok {
		t.Fatalf("add: %v %v", ok, err)
	}
	dup := m
	dup.Text = "changed"
	ok, err = s.AddMessage(dup)
	if err != nil || ok {
		t.Fatalf("dup add: %v %v", ok, err)
	}
	plain := model.Message{ID: "id2", Buffer: "#a", Kind: model.KindText, Text: "x", TS: local.Add(time.Second), Clock: 8}
	if ok, err := s.AddMessage(plain); err != nil || !ok {
		t.Fatal(ok, err)
	}
	ms, err := s.Messages("#a", 10, model.Cursor{})
	if err != nil || len(ms) != 2 {
		t.Fatalf("messages: %v %v", ms, err)
	}
	got := ms[0]
	if got.Text != "look" || !got.Mine || got.Clock != 7 || got.File == nil || *got.File != *m.File {
		t.Fatalf("got %+v", got)
	}
	if !got.TS.Equal(local) || got.TS.Location() != time.UTC {
		t.Fatalf("ts = %v", got.TS)
	}
	if ms[1].File != nil || ms[1].Mine {
		t.Fatalf("plain = %+v", ms[1])
	}
}

func TestMessagesOrderingAndPaging(t *testing.T) {
	s, _ := openTemp(t)
	// Insert in shuffled order. Order is by clock, then ts, then id; wall
	// clocks disagree with the Lamport clock on purpose (a: zero clock but
	// late ts, f and h: higher clock but earlier ts than predecessors).
	type spec struct {
		id    string
		ts    int
		clock uint64
	}
	specs := []spec{
		{"e", 2, 2}, {"a", 4, 0}, {"h", 3, 10}, {"c", 2, 1}, {"d", 2, 2},
		{"b", 1, 1}, {"g", 5, 9}, {"f", 0, 3},
	}
	at := func(sec int) time.Time { return base.Add(time.Duration(sec) * time.Second) }
	for _, sp := range specs {
		if _, err := s.AddMessage(model.Message{
			ID: sp.id, Buffer: "#x", Kind: model.KindText,
			TS: at(sp.ts), Clock: sp.clock,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// other buffer must not leak in
	s.AddMessage(model.Message{ID: "z", Buffer: "#y", TS: base})

	ids := func(ms []model.Message) string {
		var b strings.Builder
		for _, m := range ms {
			b.WriteString(m.ID)
		}
		return b.String()
	}
	cur := func(id string, sec int, clock uint64) model.Cursor {
		return model.Cursor{Clock: clock, TS: at(sec), ID: id}
	}
	cases := []struct {
		limit  int
		before model.Cursor
		want   string
	}{
		{0, model.Cursor{}, "abcdefgh"},
		{-1, model.Cursor{}, "abcdefgh"},
		{3, model.Cursor{}, "fgh"},
		{100, cur("e", 2, 2), "abcd"},
		{2, cur("e", 2, 2), "cd"},
		{2, cur("c", 2, 1), "ab"},
		{2, cur("a", 4, 0), ""},
		// cursors that are not messages
		{100, cur("", 2, 2), "abc"},
		{100, cur("", 100, 9), "abcdefg"},
		{100, model.Cursor{Clock: 1 << 40}, "abcdefgh"},
	}
	for _, c := range cases {
		ms, err := s.Messages("#x", c.limit, c.before)
		if err != nil {
			t.Fatal(err)
		}
		if got := ids(ms); got != c.want {
			t.Errorf("limit=%d before=%v: got %q want %q", c.limit, c.before, got, c.want)
		}
	}
	// Default limit is 200.
	for i := range 250 {
		s.AddMessage(model.Message{ID: fmt.Sprintf("big%03d", i), Buffer: "#big", TS: base.Add(time.Duration(i))})
	}
	ms, _ := s.Messages("#big", 0, model.Cursor{})
	if len(ms) != DefaultMessageLimit || ms[0].ID != "big050" || ms[len(ms)-1].ID != "big249" {
		t.Fatalf("default limit: n=%d first=%s", len(ms), ms[0].ID)
	}
}

func TestFindFile(t *testing.T) {
	s, _ := openTemp(t)
	c1, c2 := newCID(t).String(), newCID(t).String()
	add := func(id, buf, kind, fcid string, ts int) {
		t.Helper()
		m := model.Message{ID: id, Buffer: buf, Kind: kind, TS: base.Add(time.Duration(ts) * time.Second)}
		if fcid != "" {
			m.File = &model.FileRef{CID: fcid, Name: id}
		}
		if _, err := s.AddMessage(m); err != nil {
			t.Fatal(err)
		}
	}
	add("old", "#a", model.KindFile, c1, 1)
	add("new", "#a", model.KindFile, c1, 2) // same file reshared: newest wins
	add("two", "#a", model.KindFile, c2, 3)
	add("other", "#b", model.KindFile, c2, 4)
	add("txt", "#a", model.KindText, "", 5)

	m, err := s.FindFile("#a", c1)
	if err != nil || m.ID != "new" {
		t.Fatalf("full: %+v %v", m, err)
	}
	// Unique prefix: the part after the common "bafkrei" prefix differs.
	var p int
	for p = 0; c1[p] == c2[p]; p++ {
	}
	pre := c1[:max(p+1, MinCIDPrefix)]
	m, err = s.FindFile("#a", pre)
	if err != nil || m.ID != "new" {
		t.Fatalf("prefix %q: %+v %v", pre, m, err)
	}
	// Common prefix shared by both → ambiguous.
	if p >= MinCIDPrefix {
		_, err = s.FindFile("#a", c1[:p])
		if err == nil || !strings.Contains(err.Error(), "ambiguous") {
			t.Fatalf("ambiguous: %v", err)
		}
	} else {
		t.Fatalf("test CIDs share only %d chars", p)
	}
	// Short prefix.
	if _, err := s.FindFile("#a", c1[:5]); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("short: %v", err)
	}
	// Not found: unknown CID, wrong buffer, and a matching text message.
	if _, err := s.FindFile("#a", newCID(t).String()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("not found: %v", err)
	}
	if _, err := s.FindFile("#b", c1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other buffer: %v", err)
	}
	if m, err := s.FindFile("#b", c2[:p]); err != nil || m.ID != "other" {
		t.Fatalf("prefix in #b: %+v %v", m, err)
	}
}

func TestFiles(t *testing.T) {
	s, _ := openTemp(t)
	add := func(id, buf, kind string, clock uint64, author string) {
		t.Helper()
		m := model.Message{ID: id, Buffer: buf, Kind: kind, Author: author, Clock: clock, TS: base}
		if kind == model.KindFile {
			m.File = &model.FileRef{CID: newCID(t).String(), Name: id + ".bin", Size: 7}
		}
		if _, err := s.AddMessage(m); err != nil {
			t.Fatal(err)
		}
	}
	add("a3", "#a", model.KindFile, 3, "p1")
	add("a1", "#a", model.KindFile, 1, "p1")
	add("at", "#a", model.KindText, 2, "p1")
	add("gone", "#a", model.KindFile, 4, "p2")
	add("b1", "#b", model.KindFile, 1, "p1")
	if _, ok, err := s.HideMessage("gone", "p2"); err != nil || !ok {
		t.Fatalf("hide: %v %v", ok, err)
	}
	ids := func(buf string) string {
		t.Helper()
		ms, err := s.Files(buf)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, m := range ms {
			if m.File == nil || m.Kind != model.KindFile {
				t.Fatalf("not a file: %+v", m)
			}
			out = append(out, m.ID)
		}
		return strings.Join(out, " ")
	}
	if got := ids("#a"); got != "a1 a3" {
		t.Fatalf("#a: %q", got)
	}
	if got := ids("#none"); got != "" {
		t.Fatalf("#none: %q", got)
	}
	if got := ids(""); got != "a1 a3 b1" {
		t.Fatalf("all: %q", got)
	}
}

func TestNicks(t *testing.T) {
	s, _ := openTemp(t)
	if n, err := s.NickOf("nobody"); err != nil || n != "" {
		t.Fatalf("unknown: %q %v", n, err)
	}
	must(t, s.SeenNick("p1", "Alice", base.Add(2*time.Second)))
	must(t, s.SeenNick("p1", "Old", base)) // older: ignored
	if n, _ := s.NickOf("p1"); n != "Alice" {
		t.Fatalf("p1 = %q", n)
	}
	must(t, s.SeenNick("p2", "ALICE", base.Add(5*time.Second)))
	must(t, s.SeenNick("p3", "alice", base.Add(1*time.Second)))
	must(t, s.SeenNick("p4", "bob", base.Add(9*time.Second)))
	got, err := s.PeersByNick("aLiCe")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{"p2", "p1", "p3"}) {
		t.Fatalf("PeersByNick = %v", got)
	}
	// p3 renames: no longer alice.
	must(t, s.SeenNick("p3", "carol", base.Add(10*time.Second)))
	got, _ = s.PeersByNick("alice")
	if !slices.Equal(got, []string{"p2", "p1"}) {
		t.Fatalf("after rename = %v", got)
	}
	if got, _ := s.PeersByNick("nobody"); len(got) != 0 {
		t.Fatalf("nobody = %v", got)
	}
	// Non-ASCII case folding.
	must(t, s.SeenNick("p5", "Жора", base))
	if got, _ := s.PeersByNick("жОРА"); !slices.Equal(got, []string{"p5"}) {
		t.Fatalf("unicode = %v", got)
	}
}

func TestState(t *testing.T) {
	s, _ := openTemp(t)
	a, b, c := newCID(t), newCID(t), newCID(t)
	if k, err := s.IsKnown("L", a); err != nil || k {
		t.Fatalf("known before: %v %v", k, err)
	}
	must(t, s.MarkKnown("L", a, 1))
	must(t, s.MarkKnown("L", a, 1)) // idempotent
	if k, _ := s.IsKnown("L", a); !k {
		t.Fatal("not known")
	}
	if k, _ := s.IsKnown("M", a); k {
		t.Fatal("known in other log")
	}

	if h, err := s.Heads("L"); err != nil || len(h) != 0 {
		t.Fatalf("heads unset: %v %v", h, err)
	}
	must(t, s.SetHeads("L", []cid.Cid{c, a, b, a}))
	h, err := s.Heads("L")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{a.String(), b.String(), c.String()}
	slices.Sort(want)
	if len(h) != 3 {
		t.Fatalf("heads = %v", h)
	}
	for i := range h {
		if h[i].String() != want[i] {
			t.Fatalf("heads not sorted: %v", h)
		}
	}
	must(t, s.SetHeads("L", nil))
	if h, err := s.Heads("L"); err != nil || len(h) != 0 {
		t.Fatalf("empty heads: %v %v", h, err)
	}
	must(t, s.SetHeads("L", []cid.Cid{b}))
	if h, _ := s.Heads("L"); len(h) != 1 || !h[0].Equals(b) {
		t.Fatalf("heads = %v", h)
	}
	if h, _ := s.Heads("M"); len(h) != 0 {
		t.Fatalf("other log heads = %v", h)
	}
}

func TestConcurrentWriters(t *testing.T) {
	s, _ := openTemp(t)
	const G, N = 8, 100
	var wg sync.WaitGroup
	errs := make(chan error, G)
	for g := range G {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range N {
				m := model.Message{
					ID: fmt.Sprintf("g%d-%d", g, i), Buffer: "#c", Kind: model.KindText,
					TS: base.Add(time.Duration(g*N+i) * time.Millisecond), Clock: uint64(i),
				}
				if ok, err := s.AddMessage(m); err != nil || !ok {
					errs <- fmt.Errorf("add %s: %v %v", m.ID, ok, err)
					return
				}
				// Interleave reads and other writes.
				if i%10 == 0 {
					if _, err := s.Messages("#c", 5, model.Cursor{}); err != nil {
						errs <- err
						return
					}
					if err := s.SeenNick(fmt.Sprintf("p%d", g), "n", m.TS); err != nil {
						errs <- err
						return
					}
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	ms, err := s.Messages("#c", G*N+10, model.Cursor{})
	if err != nil || len(ms) != G*N {
		t.Fatalf("n=%d err=%v", len(ms), err)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
