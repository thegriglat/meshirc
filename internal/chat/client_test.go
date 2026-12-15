package chat

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thegriglat/meshirc/internal/invite"
	"github.com/thegriglat/meshirc/internal/keys"
	"github.com/thegriglat/meshirc/internal/model"
	"github.com/thegriglat/meshirc/internal/node"
	"github.com/thegriglat/meshirc/internal/store"
)

const waitTimeout = 45 * time.Second

// tc is a test client with its node, store and recorded events.
type tc struct {
	*Client
	t    *testing.T
	name string
	dir  string
	n    *node.Node
	st   *store.Store

	mu      sync.Mutex
	evs     []Event
	changed chan struct{}
	fetched chan string
	pumped  chan struct{}

	closeOnce sync.Once
}

func newTC(t *testing.T, name, dir string) *tc {
	t.Helper()
	if dir == "" {
		dir = t.TempDir()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	n, err := node.New(ctx, node.Config{DataDir: dir, NoDHT: true, NoMDNS: true})
	if err != nil {
		t.Fatalf("%s: node: %v", name, err)
	}
	st, err := store.Open(filepath.Join(dir, "meshirc.db"))
	if err != nil {
		n.Close()
		t.Fatalf("%s: store: %v", name, err)
	}
	k, err := keys.LoadOrCreate(filepath.Join(dir, "age.key"))
	if err != nil {
		t.Fatal(err)
	}
	x := &tc{t: t, name: name, dir: dir, n: n, st: st,
		changed: make(chan struct{}, 1), fetched: make(chan string, 16), pumped: make(chan struct{})}
	c, err := New(ctx, Options{
		Node: n, Store: st, Keys: k, Nick: name,
		DownloadDir:   filepath.Join(dir, "downloads"),
		HeadsInterval: 2 * time.Second,
		PeersInterval: 300 * time.Millisecond,
		presenceGrace: 2 * time.Second,
		Logf:          func(f string, a ...any) { t.Logf(name+": "+f, a...) },
		onAutoFetch: func(cid string, err error) {
			if err == nil {
				x.fetched <- cid
			}
		},
	})
	if err != nil {
		t.Fatalf("%s: chat.New: %v", name, err)
	}
	x.Client = c
	go x.pump()
	t.Cleanup(x.close)
	return x
}

func (x *tc) pump() {
	defer close(x.pumped)
	for ev := range x.Events() {
		x.mu.Lock()
		x.evs = append(x.evs, ev)
		x.mu.Unlock()
		select {
		case x.changed <- struct{}{}:
		default:
		}
	}
}

func (x *tc) close() {
	x.closeOnce.Do(func() {
		x.Client.Close()
		<-x.pumped
		x.n.Close()
		x.st.Close()
	})
}

// waitFor waits until some recorded event satisfies pred and returns it.
func (x *tc) waitFor(desc string, pred func(Event) bool) Event {
	x.t.Helper()
	deadline := time.After(waitTimeout)
	for {
		x.mu.Lock()
		for _, ev := range x.evs {
			if pred(ev) {
				x.mu.Unlock()
				return ev
			}
		}
		x.mu.Unlock()
		select {
		case <-x.changed:
		case <-time.After(200 * time.Millisecond):
		case <-deadline:
			x.t.Fatalf("%s: timed out waiting for %s; events:\n%s", x.name, desc, x.dump())
		}
	}
}

func (x *tc) has(pred func(Event) bool) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, ev := range x.evs {
		if pred(ev) {
			return true
		}
	}
	return false
}

func (x *tc) dump() string {
	x.mu.Lock()
	defer x.mu.Unlock()
	var b strings.Builder
	for _, ev := range x.evs {
		fmt.Fprintf(&b, "  %d %q %q %d", ev.Type, ev.Buffer, ev.Text, ev.Count)
		if ev.Msg != nil {
			fmt.Fprintf(&b, " msg{%s %s %q mine=%v}", ev.Msg.Nick, ev.Msg.Kind, ev.Msg.Text, ev.Msg.Mine)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func (x *tc) waitMsg(buffer, text string) *model.Message {
	x.t.Helper()
	ev := x.waitFor(fmt.Sprintf("message %q in %s", text, buffer), func(ev Event) bool {
		return ev.Type == EvMessage && ev.Buffer == buffer && ev.Msg != nil && ev.Msg.Text == text
	})
	return ev.Msg
}

func (x *tc) waitPeers(buffer string, min int) {
	x.t.Helper()
	x.waitFor(fmt.Sprintf("%d peers in %q", min, buffer), func(ev Event) bool {
		return ev.Type == EvPeers && ev.Buffer == buffer && ev.Count >= min
	})
}

func connect(t *testing.T, from, to *tc) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := from.n.Connect(ctx, to.n.Addrs()[0]); err != nil {
		t.Fatalf("connect %s → %s: %v", from.name, to.name, err)
	}
}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return c
}

func send(t *testing.T, x *tc, buffer, text string) {
	t.Helper()
	if err := x.Send(ctx(t), buffer, model.KindText, text); err != nil {
		t.Fatalf("%s: send %q to %s: %v", x.name, text, buffer, err)
	}
}

func isMsg(buffer, text string) func(Event) bool {
	return func(ev Event) bool {
		return ev.Type == EvMessage && ev.Buffer == buffer && ev.Msg != nil && ev.Msg.Text == text
	}
}

func TestChannels(t *testing.T) {
	a := newTC(t, "alice", "")
	b := newTC(t, "bob", "")
	e := newTC(t, "eve", "")
	connect(t, b, a)
	connect(t, e, a)
	connect(t, e, b)

	if err := a.Create(ctx(t), "#secret"); err != nil {
		t.Fatal(err)
	}
	link := mustLink(t, a, "#secret")
	inv, err := invite.Parse(link)
	if err != nil || inv.Secret == "" || inv.Inviter != a.SelfID() || inv.Channel != "#secret" {
		t.Fatalf("link %s: %+v %v", link, inv, err)
	}
	a.waitFor("joined", func(ev Event) bool { return ev.Type == EvJoined && ev.Buffer == "#secret" })
	if err := b.JoinLink(ctx(t), link); err != nil {
		t.Fatal(err)
	}
	b.waitFor("joined", func(ev Event) bool { return ev.Type == EvJoined && ev.Buffer == "#secret" })
	// eve knows the name but not the secret.
	if err := e.Join(ctx(t), "#secret", sec("wrong")); err != nil {
		t.Fatal(err)
	}
	if err := e.Join(ctx(t), "#secret", sec("other")); err == nil {
		t.Fatal("joining with a different key while joined should fail")
	}

	a.waitPeers("#secret", 1)
	b.waitPeers("#secret", 1)

	send(t, a, "#secret", "hello from alice")
	m := b.waitMsg("#secret", "hello from alice")
	if m.Nick != "alice" || m.Author != a.SelfID() || m.Mine || m.Clock == 0 {
		t.Fatalf("bob got %+v", m)
	}
	if own := a.waitMsg("#secret", "hello from alice"); !own.Mine {
		t.Fatal("own message not Mine")
	}
	send(t, b, "#secret", "hello from bob")
	a.waitMsg("#secret", "hello from bob")
	if err := b.Send(ctx(t), "#secret", model.KindAction, "waves"); err != nil {
		t.Fatal(err)
	}
	am := a.waitMsg("#secret", "waves")
	if am.Kind != model.KindAction {
		t.Fatalf("kind %q", am.Kind)
	}

	// Who lists both (self first).
	who := a.Who("#secret")
	if len(who) != 2 || !strings.HasPrefix(who[0], "alice·") || !strings.HasPrefix(who[1], "bob·") {
		t.Fatalf("Who = %v", who)
	}
	if a.NickOf(b.SelfID()) != "bob" {
		t.Fatalf("NickOf(bob) = %q", a.NickOf(b.SelfID()))
	}

	// Public channel: everyone, including eve.
	for _, x := range []*tc{a, b, e} {
		if err := x.Join(ctx(t), "#pub", ""); err != nil {
			t.Fatal(err)
		}
	}
	a.waitPeers("#pub", 2)
	send(t, e, "#pub", "public hello")
	a.waitMsg("#pub", "public hello")
	b.waitMsg("#pub", "public hello")

	// Nick change propagates with the next message.
	if err := b.SetNick("bobby"); err != nil {
		t.Fatal(err)
	}
	b.waitFor("EvNick", func(ev Event) bool { return ev.Type == EvNick && ev.Text == "bobby" })
	if b.Nick() != "bobby" {
		t.Fatal("Nick not updated")
	}
	if err := b.SetNick("bad nick"); err == nil {
		t.Fatal("nick with space accepted")
	}
	send(t, b, "#pub", "renamed")
	if m := a.waitMsg("#pub", "renamed"); m.Nick != "bobby" {
		t.Fatalf("nick = %q", m.Nick)
	}
	if a.NickOf(b.SelfID()) != "bobby" {
		t.Fatalf("NickOf after rename = %q", a.NickOf(b.SelfID()))
	}

	// eve never saw the secret channel traffic (give heads sync a chance).
	time.Sleep(3 * time.Second)
	if e.has(func(ev Event) bool { return ev.Type == EvMessage && ev.Buffer == "#secret" }) {
		t.Fatalf("eve saw secret messages:\n%s", e.dump())
	}

	// History from the cache.
	h, err := b.History("#secret", 10, model.Cursor{})
	if err != nil || len(h) != 3 {
		t.Fatalf("history = %+v, %v", h, err)
	}

	// Part.
	if err := b.Part("#pub"); err != nil {
		t.Fatal(err)
	}
	b.waitFor("parted", func(ev Event) bool { return ev.Type == EvParted && ev.Buffer == "#pub" })
	if err := b.Part("#pub"); err == nil {
		t.Fatal("double part succeeded")
	}
	if err := b.Send(ctx(t), "#pub", "", "x"); err == nil {
		t.Fatal("send to parted channel succeeded")
	}
	if got := b.Channels(); len(got) != 1 || got[0].Name != "#secret" {
		t.Fatalf("Channels = %+v", got)
	}
}

func TestCatchUpAndRestart(t *testing.T) {
	a := newTC(t, "alice", "")
	b := newTC(t, "bob", "")
	connect(t, b, a)
	for _, x := range []*tc{a, b} {
		if err := x.Join(ctx(t), "#hist", sec("s3cret")); err != nil {
			t.Fatal(err)
		}
	}
	a.waitPeers("#hist", 1)
	for i := 0; i < 3; i++ {
		send(t, a, "#hist", fmt.Sprintf("early %d", i))
		send(t, b, "#hist", fmt.Sprintf("reply %d", i))
	}
	b.waitMsg("#hist", "early 2")
	a.waitMsg("#hist", "reply 2")

	// carol joins later and catches up through heads sync.
	cdir := t.TempDir()
	c := newTC(t, "carol", cdir)
	connect(t, c, a)
	if err := c.Join(ctx(t), "#hist", sec("s3cret")); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		c.waitMsg("#hist", fmt.Sprintf("early %d", i))
		c.waitMsg("#hist", fmt.Sprintf("reply %d", i))
	}

	// carol goes offline; the others keep talking.
	c.close()
	send(t, a, "#hist", "while you were away")
	send(t, b, "#hist", "indeed")

	// carol restarts with the same data dir: the channel is re-joined
	// automatically and the missed messages arrive.
	c2 := newTC(t, "", cdir)
	if c2.SelfID() != c.SelfID() || c2.Nick() != "carol" {
		t.Fatalf("restart: id %s nick %q", c2.SelfID(), c2.Nick())
	}
	c2.waitFor("rejoined", func(ev Event) bool { return ev.Type == EvJoined && ev.Buffer == "#hist" })
	if chs := c2.Channels(); len(chs) != 1 || chs[0].Secret != sec("s3cret") {
		t.Fatalf("channels after restart: %+v", chs)
	}
	connect(t, c2, a)
	c2.waitMsg("#hist", "while you were away")
	c2.waitMsg("#hist", "indeed")
	if c2.has(isMsg("#hist", "early 0")) {
		t.Fatal("old message re-emitted after restart")
	}
	h, err := c2.History("#hist", 0, model.Cursor{})
	if err != nil || len(h) != 8 {
		t.Fatalf("history after restart: %d %v", len(h), err)
	}
	if c2.NickOf(a.SelfID()) != "alice" {
		t.Fatalf("nick cache not warmed: %q", c2.NickOf(a.SelfID()))
	}
}

func TestFiles(t *testing.T) {
	a := newTC(t, "alice", "")
	b := newTC(t, "bob", "")
	connect(t, b, a)
	for _, x := range []*tc{a, b} {
		if err := x.Join(ctx(t), "#files", sec("k")); err != nil {
			t.Fatal(err)
		}
	}
	a.waitPeers("#files", 1)

	data := make([]byte, 700<<10)
	rand.Read(data)
	src := filepath.Join(t.TempDir(), "report final.bin")
	if err := os.WriteFile(src, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.Share(ctx(t), "#files", src); err != nil {
		t.Fatal(err)
	}
	if err := a.Share(ctx(t), "#files", t.TempDir()); err == nil {
		t.Fatal("sharing a directory succeeded")
	}
	if err := a.Share(ctx(t), "@"+b.SelfID(), src); err == nil {
		t.Fatal("sharing in a DM succeeded")
	}
	isFile := func(ev Event) bool {
		return ev.Type == EvMessage && ev.Buffer == "#files" && ev.Msg != nil && ev.Msg.Kind == model.KindFile
	}
	own := a.waitFor("own file message", isFile).Msg
	if !own.Mine || own.File.Name != "report final.bin" || own.File.Size != int64(len(data)) {
		t.Fatalf("own file msg %+v %+v", own, own.File)
	}
	shared := a.waitFor("shared", func(ev Event) bool {
		return ev.Type == EvTransfer && strings.HasPrefix(ev.Text, "shared report final.bin")
	})
	if x := shared.Xfer; x == nil || !x.Upload || x.State != XferDone || x.CID != own.File.CID || x.Path != src {
		t.Fatalf("upload state %+v", shared.Xfer)
	}
	m := b.waitFor("file message", isFile).Msg
	if m.File.CID != own.File.CID {
		t.Fatal("CID mismatch")
	}
	for _, buf := range []string{"#files", ""} {
		fs, err := b.Files(buf)
		if err != nil || len(fs) != 1 || fs[0].File == nil || fs[0].File.CID != m.File.CID || fs[0].Buffer != "#files" {
			t.Fatalf("Files(%q) = %+v, %v", buf, fs, err)
		}
	}
	// Auto-fetch pulls the blocks, so the file survives alice going away.
	select {
	case got := <-b.fetched:
		if got != m.File.CID {
			t.Fatalf("auto-fetched %s", got)
		}
	case <-time.After(waitTimeout):
		t.Fatal("auto-fetch did not finish")
	}
	a.close()

	dl := t.TempDir()
	if err := os.WriteFile(filepath.Join(dl, "report final.bin"), []byte("existing"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := b.Get(ctx(t), "#files", m.File.CID[:12], dl); err != nil {
		t.Fatal(err)
	}
	ev := b.waitFor("saved", func(ev Event) bool { return ev.Type == EvTransfer && strings.HasPrefix(ev.Text, "saved ") })
	want := filepath.Join(dl, "report final (1).bin")
	if !strings.Contains(ev.Text, want) {
		t.Fatalf("transfer text %q, want path %s", ev.Text, want)
	}
	if x := ev.Xfer; x == nil || x.Upload || x.State != XferDone || x.CID != m.File.CID || x.Path != want ||
		x.Done != int64(len(data)) || x.Percent() != 100 {
		t.Fatalf("transfer state %+v", ev.Xfer)
	}
	got, err := os.ReadFile(want)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("downloaded file differs (%d bytes, %v)", len(got), err)
	}
	if old, _ := os.ReadFile(filepath.Join(dl, "report final.bin")); string(old) != "existing" {
		t.Fatal("existing file overwritten")
	}
	entries, _ := os.ReadDir(dl)
	if len(entries) != 2 {
		t.Fatalf("leftover files: %v", entries)
	}
	if err := b.Get(ctx(t), "#files", "bafyzzzzzzzz", dl); err == nil {
		t.Fatal("Get of unknown CID succeeded")
	}
	if err := b.Get(ctx(t), "@"+a.SelfID(), m.File.CID, dl); err == nil {
		t.Fatal("Get in DM succeeded")
	}
}

func TestDMAndInvites(t *testing.T) {
	a := newTC(t, "alice", "")
	b := newTC(t, "bob", "")
	e := newTC(t, "eve", "")
	connect(t, b, a)
	connect(t, e, a)
	connect(t, e, b)

	// DM by peer ID; bob learns alice's nick and age key from it.
	buf, err := a.Msg(ctx(t), b.SelfID(), "psst bob")
	if err != nil || buf != "@"+b.SelfID() {
		t.Fatalf("Msg = %q, %v", buf, err)
	}
	a.waitMsg(buf, "psst bob")
	ab := "@" + a.SelfID()
	b.waitFor("dm opened", func(ev Event) bool { return ev.Type == EvDMOpened && ev.Buffer == ab && ev.Text == "alice" })
	if m := b.waitMsg(ab, "psst bob"); m.Mine || m.Nick != "alice" {
		t.Fatalf("bob got %+v", m)
	}
	// Reply by nick, with and without the ·abcd suffix.
	if _, err := b.Msg(ctx(t), "alice", "hi alice"); err != nil {
		t.Fatal(err)
	}
	a.waitMsg(buf, "hi alice")
	if _, err := b.Msg(ctx(t), "alice·"+a.SelfID()[len(a.SelfID())-4:], "again"); err != nil {
		t.Fatal(err)
	}
	a.waitMsg(buf, "again")
	if err := b.Send(ctx(t), ab, model.KindAction, "nods"); err != nil {
		t.Fatal(err)
	}
	a.waitMsg(buf, "nods")
	// DMs live in memory only: History has them, the store none.
	for _, x := range []struct {
		c   *tc
		buf string
	}{{a, buf}, {b, ab}} {
		if h, err := x.c.History(x.buf, 0, model.Cursor{}); err != nil || len(h) != 4 {
			t.Fatalf("%s: DM history = %d, %v", x.c.name, len(h), err)
		}
		if h, err := x.c.st.Messages(x.buf, 0, model.Cursor{}); err != nil || len(h) != 0 {
			t.Fatalf("%s: %d DMs stored (%v)", x.c.name, len(h), err)
		}
	}
	if _, err := b.Msg(ctx(t), "nobody", "x"); err == nil {
		t.Fatal("unknown nick accepted")
	}

	// Addressed invite by nick: alice knows bob's age key from his DM.
	if err := a.Create(ctx(t), "#priv"); err != nil {
		t.Fatal(err)
	}
	if err := a.Invite(ctx(t), "bob", "#priv"); err != nil {
		t.Fatal(err)
	}
	im := b.waitFor("invite dm", func(ev Event) bool {
		return ev.Type == EvMessage && ev.Buffer == ab && ev.Msg != nil && ev.Msg.Kind == model.KindInvite
	}).Msg
	inv, err := invite.Parse(im.Text)
	if err != nil || inv.Sealed == "" || inv.Secret != "" || inv.Inviter != a.SelfID() {
		t.Fatalf("invite %q: %+v %v", im.Text, inv, err)
	}
	// Eve intercepts the link: useless to her.
	if err := e.JoinLink(ctx(t), im.Text); err == nil || !strings.Contains(err.Error(), "addressed to someone else") {
		t.Fatalf("eve JoinLink: %v", err)
	}
	if err := b.JoinLink(ctx(t), im.Text); err != nil {
		t.Fatal(err)
	}
	b.waitFor("joined #priv", func(ev Event) bool { return ev.Type == EvJoined && ev.Buffer == "#priv" })
	a.waitPeers("#priv", 1)
	send(t, a, "#priv", "welcome bob")
	b.waitMsg("#priv", "welcome bob")

	// Invite by peer ID: addressed once eve's age key is known (her DM).
	if _, err := e.Msg(ctx(t), a.SelfID(), "hi"); err != nil {
		t.Fatal(err)
	}
	a.waitMsg("@"+e.SelfID(), "hi")
	if err := a.Invite(ctx(t), e.SelfID(), "#priv"); err != nil {
		t.Fatal(err)
	}
	link := e.waitFor("peer ID invite", func(ev Event) bool {
		return ev.Type == EvMessage && ev.Buffer == "@"+a.SelfID() && ev.Msg != nil && ev.Msg.Kind == model.KindInvite
	}).Msg.Text
	if !strings.Contains(link, "e=") {
		t.Fatalf("peer ID invite %q", link)
	}
	if err := a.Invite(ctx(t), a.SelfID(), "#priv"); err == nil {
		t.Fatal("invite to own peer ID accepted")
	}
	if err := a.Invite(ctx(t), newTC(t, "frank", "").SelfID(), "#priv"); err == nil ||
		!strings.Contains(err.Error(), "offline") {
		t.Fatalf("invite to an unreachable peer: %v", err)
	}
	if err := b.JoinLink(ctx(t), link); err == nil {
		t.Fatal("bob opened eve's invite")
	}
	if err := e.JoinLink(ctx(t), link); err != nil {
		t.Fatal(err)
	}
	e.waitFor("eve joined", func(ev Event) bool { return ev.Type == EvJoined && ev.Buffer == "#priv" })
	e.waitMsg("#priv", "welcome bob") // history catch-up
	// A bare age key: refused, pointing to the peer ID (no visible links).
	k, _ := keys.LoadOrCreate(filepath.Join(t.TempDir(), "x.key"))
	if err := a.Invite(ctx(t), k.Recipient(), "#priv"); err == nil || !strings.Contains(err.Error(), "/invite <peer ID>") {
		t.Fatalf("Invite(age): %v", err)
	}
	if err := a.Invite(ctx(t), "bob", "#nope"); err == nil {
		t.Fatal("invite to unjoined channel accepted")
	}

	// Public channel: plain link.
	if err := a.Join(ctx(t), "#open", ""); err != nil {
		t.Fatal(err)
	}
	// An old ID card counts as its peer ID (its age key is ignored).
	if err := a.Invite(ctx(t), OldIDCardPrefix+e.SelfID()+"?age="+k.Recipient(), "#open"); err != nil {
		t.Fatal(err)
	}
	link = e.waitFor("public invite", func(ev Event) bool {
		return ev.Type == EvMessage && ev.Buffer == "@"+a.SelfID() && ev.Msg != nil &&
			ev.Msg.Kind == model.KindInvite && strings.Contains(ev.Msg.Text, "/open")
	}).Msg.Text
	if strings.Contains(link, "e=") || strings.Contains(link, "k=") {
		t.Fatalf("public invite = %q", link)
	}

	// Plain invite to a peer whose age key is unknown falls back to k=.
	if err := e.Join(ctx(t), "#eveonly", sec("zzz")); err != nil {
		t.Fatal(err)
	}
	if err := e.Invite(ctx(t), b.SelfID(), "#eveonly"); err != nil {
		t.Fatal(err)
	}
	eb := "@" + e.SelfID()
	pm := b.waitFor("plain invite", func(ev Event) bool {
		return ev.Type == EvMessage && ev.Buffer == eb && ev.Msg != nil && ev.Msg.Kind == model.KindInvite
	}).Msg
	// eve had never talked to bob, so his age key was unknown to her.
	if inv, err := invite.Parse(pm.Text); err != nil || inv.Secret != sec("zzz") {
		t.Fatalf("plain invite %q: %+v %v", pm.Text, inv, err)
	}
}

func TestResolveAmbiguous(t *testing.T) {
	a := newTC(t, "alice", "")
	p1 := newTC(t, "x1", "").SelfID()
	p2 := newTC(t, "x2", "").SelfID()
	now := time.Now()
	a.st.SeenNick(p1, "twin", now)
	a.st.SeenNick(p2, "twin", now)
	_, err := a.resolvePeer("twin")
	if err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("err = %v", err)
	}
	id, err := a.resolvePeer("twin·" + p2[len(p2)-4:])
	if err != nil || id.String() != p2 {
		t.Fatalf("suffix resolve = %s, %v", id, err)
	}
	if id, err := a.resolvePeer(p1); err != nil || id.String() != p1 {
		t.Fatalf("id resolve = %s, %v", id, err)
	}
	if _, err := a.resolvePeer(a.SelfID()); err == nil {
		t.Fatal("resolved self")
	}
}

func TestCloseIdempotent(t *testing.T) {
	a := newTC(t, "alice", "")
	if err := a.Join(ctx(t), "#x", ""); err != nil {
		t.Fatal(err)
	}
	a.Close()
	a.Close()
	if err := a.Join(ctx(t), "#y", ""); err == nil {
		t.Fatal("join after close")
	}
	if err := a.Send(ctx(t), "#x", "", "hi"); err == nil {
		t.Fatal("send after close")
	}
}
