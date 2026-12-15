package chat

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thegriglat/meshirc/internal/model"
)

func isAway(peerID string) func(Event) bool {
	return func(ev Event) bool { return ev.Type == EvAway && ev.Text == peerID }
}

func (x *tc) count(pred func(Event) bool) int {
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

// waitCount waits until pred matched at least n events.
func (x *tc) waitCount(desc string, n int, pred func(Event) bool) {
	x.t.Helper()
	deadline := time.Now().Add(waitTimeout)
	for x.count(pred) < n {
		if time.Now().After(deadline) {
			x.t.Fatalf("%s: timed out waiting for %d× %s; events:\n%s", x.name, n, desc, x.dump())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestAway(t *testing.T) {
	a := newTC(t, "alice", "")
	b := newTC(t, "bob", "")
	e := newTC(t, "eve", "")
	connect(t, b, a)
	connect(t, e, a)

	if err := a.Create(ctx(t), "#team"); err != nil {
		t.Fatal(err)
	}
	link := mustLink(t, a, "#team")
	if err := b.JoinLink(ctx(t), link); err != nil {
		t.Fatal(err)
	}
	a.waitPeers("#team", 1)
	b.waitPeers("#team", 1)

	if err := a.SetAway(ctx(t), "  out\tfor lunch "); err != nil {
		t.Fatal(err)
	}
	if got := a.Away(); got != "out for lunch" {
		t.Fatalf("Away() = %q", got)
	}
	a.waitFor("own EvAway", isAway(a.SelfID()))
	if text, ok := a.PeerAway(a.SelfID()); !ok || text != "out for lunch" {
		t.Fatalf("own PeerAway = %q %v", text, ok)
	}

	// bob shares #team: learns it from the sealed topic announcement.
	ev := b.waitFor("alice away", isAway(a.SelfID()))
	if ev.Buffer != "#team" {
		t.Fatalf("learned in %q", ev.Buffer)
	}
	if text, ok := b.PeerAway(a.SelfID()); !ok || text != "out for lunch" {
		t.Fatalf("bob: PeerAway(alice) = %q %v", text, ok)
	}

	// Two DMs from bob: exactly one automatic reply.
	dm := model.DMBuffer(a.SelfID())
	for _, text := range []string{"hi", "are you there?"} {
		if _, err := b.Msg(ctx(t), a.SelfID(), text); err != nil {
			t.Fatal(err)
		}
		a.waitMsg(model.DMBuffer(b.SelfID()), text)
	}
	isReply := func(ev Event) bool {
		return ev.Type == EvNotice && ev.Buffer == dm && strings.Contains(ev.Text, "is away: out for lunch")
	}
	rep := b.waitFor("auto-reply", isReply)
	if !strings.HasPrefix(rep.Text, "alice·") {
		t.Fatalf("reply %q", rep.Text)
	}
	time.Sleep(500 * time.Millisecond)
	if n := b.count(isReply); n != 1 {
		t.Fatalf("%d auto-replies, want 1", n)
	}
	// The reply is not a message: nothing cached.
	if msgs, _ := b.History(dm, 10, model.Cursor{}); len(msgs) != 2 {
		t.Fatalf("bob's DM history: %d messages", len(msgs))
	}
	// alice is not away from bob's view, so bob's DMs never trigger a reply
	// back at alice; eve, who shares nothing with alice, knows nothing.
	if _, ok := a.PeerAway(b.SelfID()); ok {
		t.Fatal("bob is not away")
	}
	if _, ok := e.PeerAway(a.SelfID()); ok {
		t.Fatal("eve learned alice's away state without a shared channel or DM")
	}

	// Back: bob learns it in the channel.
	if err := a.SetAway(ctx(t), ""); err != nil {
		t.Fatal(err)
	}
	b.waitCount("alice back", 2, isAway(a.SelfID()))
	waitUntil(t, "bob sees alice back", func() bool { _, ok := b.PeerAway(a.SelfID()); return !ok })
	if _, err := b.Msg(ctx(t), a.SelfID(), "back?"); err != nil {
		t.Fatal(err)
	}
	a.waitMsg(model.DMBuffer(b.SelfID()), "back?")
	time.Sleep(300 * time.Millisecond)
	if n := b.count(isReply); n != 1 {
		t.Fatalf("auto-reply while not away (%d)", n)
	}

	// A new away period: one new reply, also to eve (DM only). eve learns
	// the state from the reply.
	if err := a.SetAway(ctx(t), "brb"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Msg(ctx(t), a.SelfID(), "ping"); err != nil {
		t.Fatal(err)
	}
	e.waitFor("reply to eve", func(ev Event) bool {
		return ev.Type == EvNotice && ev.Buffer == dm && strings.HasSuffix(ev.Text, "is away: brb")
	})
	if text, ok := e.PeerAway(a.SelfID()); !ok || text != "brb" {
		t.Fatalf("eve: PeerAway(alice) = %q %v", text, ok)
	}
	// alice's own DMs carry the state too: eve sees "back" from the next one.
	if err := a.SetAway(ctx(t), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Msg(ctx(t), e.SelfID(), "here now"); err != nil {
		t.Fatal(err)
	}
	e.waitMsg(dm, "here now")
	waitUntil(t, "eve sees alice back", func() bool { _, ok := e.PeerAway(a.SelfID()); return !ok })

	if err := a.SetAway(ctx(t), strings.Repeat("x", MaxAwayLen+1)); err == nil {
		t.Fatal("overlong away accepted")
	}
}

func waitUntil(t *testing.T, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(waitTimeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s", desc)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestPingAndRetry(t *testing.T) {
	a := newTC(t, "alice", "")
	b := newTC(t, "bob", "")
	c := newTC(t, "carol", "")
	connect(t, b, a)
	if _, err := b.Msg(ctx(t), a.SelfID(), "hello"); err != nil { // so bob knows the nick
		t.Fatal(err)
	}

	res, err := b.Ping(ctx(t), a.SelfID(), false)
	if err != nil {
		t.Fatalf("ping: %v", err)
	}
	if res.Peer != a.SelfID() || res.RTT <= 0 || res.Relayed {
		t.Fatalf("ping result %+v", res)
	}
	if res, err := b.Ping(ctx(t), "@"+a.SelfID(), false); err != nil || res.Peer != a.SelfID() {
		t.Fatalf("ping @id: %+v %v", res, err)
	}

	// carol has no connection to alice and cannot find her (no DHT).
	res, err = c.Ping(ctx(t), a.SelfID(), false)
	if !errors.Is(err, ErrNotConnected) || res.Peer != a.SelfID() {
		t.Fatalf("offline ping: %+v %v", res, err)
	}
	if _, err := c.Ping(ctx(t), a.SelfID(), true); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("offline ping with connect: %v", err)
	}
	if _, err := c.Ping(ctx(t), "nobody", false); err == nil {
		t.Fatal("ping of an unknown nick")
	}

	// Retry: these nodes run without the DHT (node tests cover the search).
	if _, err := a.Retry(ctx(t), ""); err == nil {
		t.Fatal("retry without channels")
	}
	if err := a.Join(ctx(t), "#r", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Retry(ctx(t), "#r"); !errors.Is(err, ErrNoDHT) {
		t.Fatalf("retry without DHT: %v", err)
	}
	if _, err := a.Retry(ctx(t), "#nope"); err == nil {
		t.Fatal("retry of a channel not joined")
	}
}

func TestSettings(t *testing.T) {
	dir := t.TempDir()
	a := newTC(t, "alice", dir)
	for k, want := range map[string]string{
		SettingHighlight: "", SettingBell: "off", SettingAutofetch: "50",
		SettingDownloads: filepath.Join(dir, "downloads"),
	} {
		if v, err := a.Setting(k); err != nil || v != want {
			t.Errorf("default %s = %q %v, want %q", k, v, err, want)
		}
	}
	if _, err := a.Setting("colour"); !errors.Is(err, ErrUnknownSetting) {
		t.Fatalf("unknown key: %v", err)
	}
	bad := map[string]string{
		SettingBell: "maybe", SettingAutofetch: "-1", "colour": "red",
		SettingHighlight: strings.Repeat("w", 65),
	}
	for k, v := range bad {
		if _, err := a.SetSetting(k, v); err == nil {
			t.Errorf("SetSetting(%s, %q) accepted", k, v)
		}
	}
	dl := filepath.Join(t.TempDir(), "dl")
	set := map[string][2]string{
		SettingHighlight: {" deploy , Release,deploy,, on call ", "deploy,Release,on call"},
		SettingBell:      {"YES", "on"},
		SettingAutofetch: {"0", "0"},
		SettingDownloads: {dl, dl},
	}
	for k, v := range set {
		got, err := a.SetSetting(k, v[0])
		if err != nil || got != v[1] {
			t.Errorf("SetSetting(%s, %q) = %q %v, want %q", k, v[0], got, err, v[1])
		}
	}
	if a.autoFetchMax() >= 0 || a.downloadDir() != dl {
		t.Fatalf("not applied: autofetch %d, downloads %q", a.autoFetchMax(), a.downloadDir())
	}
	a.close()

	// Persisted; reset to the default with "".
	a = newTC(t, "alice", dir)
	for k, v := range set {
		if got, _ := a.Setting(k); got != v[1] {
			t.Errorf("after restart %s = %q, want %q", k, got, v[1])
		}
	}
	if v, err := a.SetSetting(SettingAutofetch, ""); err != nil || v != "50" || a.autoFetchMax() != DefaultAutoFetchMax {
		t.Fatalf("reset autofetch: %q %v %d", v, err, a.autoFetchMax())
	}
	if v, _ := a.SetSetting(SettingAutofetch, "7MB"); v != "7" || a.autoFetchMax() != 7<<20 {
		t.Fatalf("7MB: %q %d", v, a.autoFetchMax())
	}
	if w := HighlightWords("a, b c ,,d"); len(w) != 3 || w[1] != "b c" {
		t.Fatalf("HighlightWords = %q", w)
	}
}
