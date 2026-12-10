package chat

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/thegriglat/meshirc/internal/model"
)

func TestFingerprint(t *testing.T) {
	a := newTC(t, "alice", "")
	fp, err := Fingerprint(a.SelfID())
	if err != nil {
		t.Fatal(err)
	}
	g := strings.Split(fp, " ")
	if len(g) != 5 || len(fp) != 24 {
		t.Fatalf("fingerprint %q", fp)
	}
	if fp2, _ := Fingerprint(a.SelfID()); fp2 != fp {
		t.Fatal("not stable")
	}
	if _, err := Fingerprint("garbage"); err == nil {
		t.Fatal("garbage accepted")
	}
	w, err := a.Whois("alice")
	if err != nil || !w.Self || w.Fingerprint != fp || w.Age != a.IDCard()[strings.Index(a.IDCard(), "age=")+4:] || !w.Online() {
		t.Fatalf("self whois = %+v, %v", w, err)
	}
}

func countEvents(x *tc, pred func(Event) bool) int {
	x.mu.Lock()
	defer x.mu.Unlock()
	n := 0
	for _, ev := range x.evs {
		if pred(ev) {
			n++
		}
	}
	return n
}

func TestWhoisRenameSpoof(t *testing.T) {
	a := newTC(t, "alice", "")
	b := newTC(t, "bob", "")
	e := newTC(t, "eve", "")
	connect(t, b, a)
	connect(t, e, a)
	connect(t, e, b)
	for _, x := range []*tc{a, b, e} {
		if err := x.Join(ctx(t), "#c", ""); err != nil {
			t.Fatal(err)
		}
	}
	a.waitPeers("#c", 2)
	b.waitPeers("#c", 2)
	e.waitPeers("#c", 2)
	send(t, b, "#c", "hi from bob")
	a.waitMsg("#c", "hi from bob")

	w, err := a.Whois("bob")
	if err != nil {
		t.Fatal(err)
	}
	fp, _ := Fingerprint(b.SelfID())
	if w.PeerID != b.SelfID() || w.Self || w.Nick != "bob" || w.Fingerprint != fp || w.Conn != "direct" ||
		!w.Online() || !slices.Equal(w.Channels, []string{"#c"}) || !strings.HasPrefix(w.Age, "age1") ||
		w.LastSeen.IsZero() || len(w.PastNicks) != 0 || w.Ignored {
		t.Fatalf("whois bob = %+v", w)
	}
	if _, err := a.Whois("nobody"); err == nil {
		t.Fatal("unknown nick resolved")
	}

	// rename: a plain notice, and the old nick is remembered
	bShort := shortID(b.SelfID())
	if err := b.SetNick("robert"); err != nil {
		t.Fatal(err)
	}
	send(t, b, "#c", "call me robert")
	a.waitMsg("#c", "call me robert")
	a.waitFor("rename notice", func(ev Event) bool {
		return ev.Type == EvNotice && ev.Buffer == "#c" && ev.Text == "bob·"+bShort+" is now known as robert"
	})
	if w, _ = a.Whois("robert"); w.PeerID != b.SelfID() || !slices.Equal(w.PastNicks, []string{"bob"}) {
		t.Fatalf("whois robert = %+v", w)
	}
	if w, _ = a.Whois("bob"); w.PeerID != b.SelfID() {
		t.Fatalf("whois by old nick = %+v", w)
	}

	// eve takes the nick robert: one warning, however often she writes
	if err := e.SetNick("robert"); err != nil {
		t.Fatal(err)
	}
	send(t, e, "#c", "i am robert, honest")
	a.waitMsg("#c", "i am robert, honest")
	want := "warning: nick robert is now used by a different key (robert·" + shortID(e.SelfID()) +
		", before: robert·" + bShort + ") — /whois to check"
	isWarn := func(ev Event) bool { return ev.Type == EvWarning && ev.Buffer == "#c" && ev.Text == want }
	a.waitFor("spoof warning", isWarn)
	send(t, e, "#c", "really")
	a.waitMsg("#c", "really")
	if _, err := e.Msg(ctx(t), a.SelfID(), "psst"); err != nil {
		t.Fatal(err)
	}
	a.waitMsg("@"+e.SelfID(), "psst")
	if n := countEvents(a, func(ev Event) bool { return ev.Type == EvWarning }); n != 1 {
		t.Fatalf("%d warnings:\n%s", n, a.dump())
	}
	// bob saw no warning about himself... but does about eve
	b.waitFor("bob warned", func(ev Event) bool { return ev.Type == EvWarning && strings.Contains(ev.Text, "(you)") })

	_, err = a.Whois("robert")
	var amb *AmbiguousError
	if !errors.As(err, &amb) || len(amb.IDs) != 2 || !slices.Contains(amb.Candidates, "robert·"+bShort) {
		t.Fatalf("ambiguous whois: %v", err)
	}
	if w, err = a.Whois("robert·" + bShort); err != nil || w.PeerID != b.SelfID() {
		t.Fatalf("whois nick·abcd = %+v, %v", w, err)
	}

	// offline
	eid := e.SelfID()
	e.close()
	deadline := time.Now().Add(waitTimeout)
	for {
		w, err = a.Whois(eid)
		if err != nil {
			t.Fatal(err)
		}
		if !w.Online() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("eve still online: %+v", w)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if w.Conn != "not connected" || w.LastSeen.IsZero() || !slices.Equal(w.Channels, []string{"#c"}) {
		t.Fatalf("whois offline = %+v", w)
	}
}

func TestIgnore(t *testing.T) {
	a := newTC(t, "alice", "")
	b := newTC(t, "bob", "")
	connect(t, b, a)
	for _, x := range []*tc{a, b} {
		if err := x.Join(ctx(t), "#c", ""); err != nil {
			t.Fatal(err)
		}
	}
	a.waitPeers("#c", 1)
	b.waitPeers("#c", 1)
	send(t, b, "#c", "before")
	a.waitMsg("#c", "before")

	if _, err := a.Ignore("alice"); err == nil {
		t.Fatal("ignored self")
	}
	id, err := a.Ignore("bob")
	if err != nil || id != b.SelfID() {
		t.Fatalf("Ignore = %q, %v", id, err)
	}
	if _, err := a.Ignore("bob"); err == nil {
		t.Fatal("ignored twice")
	}
	if ig := a.Ignored(); !slices.Equal(ig, []string{b.SelfID()}) {
		t.Fatalf("Ignored = %v", ig)
	}
	if w, _ := a.Whois("bob"); !w.Ignored {
		t.Fatal("whois: not ignored")
	}

	send(t, b, "#c", "hidden")
	// the entry is received and stored, just not shown
	deadline := time.Now().Add(waitTimeout)
	for {
		all, _ := a.st.Messages("#c", 0, model.Cursor{})
		if slices.ContainsFunc(all, func(m model.Message) bool { return m.Text == "hidden" }) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("ignored message not stored")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if _, err := b.Msg(ctx(t), a.SelfID(), "dm while ignored"); err != nil {
		t.Fatal(err)
	}
	send(t, a, "#c", "own line")
	a.waitMsg("#c", "own line")
	time.Sleep(300 * time.Millisecond)
	if a.has(func(ev Event) bool {
		return ev.Msg != nil && (ev.Msg.Text == "hidden" || ev.Msg.Text == "dm while ignored")
	}) {
		t.Fatalf("ignored peer's message emitted:\n%s", a.dump())
	}
	hist, _ := a.History("#c", 0, model.Cursor{})
	if slices.ContainsFunc(hist, func(m model.Message) bool { return m.Author == b.SelfID() }) {
		t.Fatalf("history shows ignored peer: %+v", hist)
	}
	if dm, _ := a.st.Messages("@"+b.SelfID(), 0, model.Cursor{}); len(dm) != 0 {
		t.Fatalf("ignored DM stored: %+v", dm)
	}

	if _, err := a.Unignore("bob"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Unignore("bob"); err == nil {
		t.Fatal("unignored twice")
	}
	hist, _ = a.History("#c", 0, model.Cursor{})
	var texts []string
	for _, m := range hist {
		texts = append(texts, m.Text)
	}
	if !slices.Equal(texts, []string{"before", "hidden", "own line"}) {
		t.Fatalf("history after unignore = %q", texts)
	}
	send(t, b, "#c", "after")
	a.waitMsg("#c", "after")
}

func TestVisibleHistoryPaging(t *testing.T) {
	a := newTC(t, "alice", "")
	base := time.Now().Add(-time.Hour)
	for i := range 10 {
		author := "pX"
		if i < 2 {
			author = "pY"
		}
		_, _ = a.st.AddMessage(model.Message{ID: string(rune('a' + i)), Buffer: "#h", Author: author,
			Kind: model.KindText, Text: string(rune('a' + i)), TS: base.Add(time.Duration(i) * time.Second), Clock: uint64(i + 1)})
	}
	p := a.prefs()
	p.mu.Lock()
	p.ignored["pX"] = true
	p.mu.Unlock()
	got, err := a.History("#h", 3, model.Cursor{})
	if err != nil || len(got) != 2 || got[0].Text != "a" || got[1].Text != "b" {
		t.Fatalf("History = %+v, %v", got, err)
	}
}

func TestNotifyLevels(t *testing.T) {
	a := newTC(t, "alice", "")
	b := newTC(t, "bob", "")
	connect(t, b, a)
	if err := a.Join(ctx(t), "#Chan", ""); err != nil {
		t.Fatal(err)
	}
	if l := a.NotifyLevel("#chan"); l != NotifyAll {
		t.Fatalf("default = %q", l)
	}
	buf, err := a.SetNotifyLevel("#chan", NotifyNone)
	if err != nil || buf != "#Chan" {
		t.Fatalf("SetNotifyLevel = %q, %v", buf, err)
	}
	if l := a.NotifyLevel("#CHAN"); l != NotifyNone {
		t.Fatalf("level = %q", l)
	}
	if _, err := a.SetNotifyLevel("#chan", "loud"); err == nil {
		t.Fatal("bad level accepted")
	}
	if _, err := b.Msg(ctx(t), a.SelfID(), "hi"); err != nil {
		t.Fatal(err)
	}
	a.waitMsg("@"+b.SelfID(), "hi")
	if buf, err = a.SetNotifyLevel("@bob", NotifyMentions); err != nil || buf != "@"+b.SelfID() {
		t.Fatalf("SetNotifyLevel(@bob) = %q, %v", buf, err)
	}
	if l := a.NotifyLevel(buf); l != NotifyMentions {
		t.Fatalf("dm level = %q", l)
	}
	lv, _ := a.st.NotifyLevels()
	if lv["#chan"] != "none" || lv[buf] != "mentions" {
		t.Fatalf("stored = %v", lv)
	}
	if _, err := a.SetNotifyLevel("#chan", NotifyAll); err != nil {
		t.Fatal(err)
	}
	if lv, _ = a.st.NotifyLevels(); len(lv) != 1 {
		t.Fatalf("stored after all = %v", lv)
	}
	if l, ok := ParseNotifyLevel(" Mentions "); !ok || l != NotifyMentions {
		t.Fatal("ParseNotifyLevel")
	}
}
