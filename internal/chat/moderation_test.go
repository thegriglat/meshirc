package chat

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ipfs/go-cid"

	"github.com/thegriglat/meshirc/internal/invite"
	"github.com/thegriglat/meshirc/internal/mlog"
	"github.com/thegriglat/meshirc/internal/model"
	"github.com/thegriglat/meshirc/internal/store"
)

// payloadOf returns the payload CID of the log entry id, read from x's
// blockstore (the skeleton is always kept).
func payloadOf(t *testing.T, x *tc, id string) cid.Cid {
	t.Helper()
	c, err := cid.Decode(id)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := x.n.Blocks().Get(ctx(t), c)
	if err != nil {
		t.Fatalf("%s: entry %s: %v", x.name, id, err)
	}
	e, err := mlog.Decode(raw)
	if err != nil || !e.Payload.Defined() {
		t.Fatalf("entry %s: %+v %v", id, e, err)
	}
	return e.Payload
}

func hasBlock(t *testing.T, x *tc, c cid.Cid) bool {
	t.Helper()
	ok, err := x.n.Blocks().Has(ctx(t), c)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func isDeleted(buffer, id string) func(Event) bool {
	return func(ev Event) bool {
		return ev.Type == EvDeleted && ev.Buffer == buffer && ev.Msg != nil && ev.Msg.ID == id
	}
}

func TestDeleteMessages(t *testing.T) {
	a := newTC(t, "alice", "")
	b := newTC(t, "bob", "")
	connect(t, b, a)
	for _, x := range []*tc{a, b} {
		if err := x.Join(ctx(t), "#t", sec("k")); err != nil {
			t.Fatal(err)
		}
	}
	a.waitPeers("#t", 1)
	b.waitPeers("#t", 1)

	send(t, a, "#t", "my password is hunter2")
	secret := b.waitMsg("#t", "my password is hunter2")
	payload := payloadOf(t, b, secret.ID)
	if !hasBlock(t, b, payload) {
		t.Fatal("bob has no payload before the delete")
	}

	// A file, auto-fetched by bob.
	data := make([]byte, 300<<10)
	rand.Read(data)
	src := filepath.Join(t.TempDir(), "keys.txt")
	if err := os.WriteFile(src, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.Share(ctx(t), "#t", src); err != nil {
		t.Fatal(err)
	}
	fileMsg := b.waitFor("file", func(ev Event) bool {
		return ev.Type == EvMessage && ev.Buffer == "#t" && ev.Msg != nil && ev.Msg.Kind == model.KindFile
	}).Msg
	select {
	case <-b.fetched:
	case <-time.After(waitTimeout):
		t.Fatal("auto-fetch did not finish")
	}
	root, _ := cid.Decode(fileMsg.File.CID)
	if !hasBlock(t, b, root) {
		t.Fatal("file not fetched")
	}

	// Only the author may delete.
	if err := b.Delete(ctx(t), "#t", secret.ID); err == nil {
		t.Fatal("bob deleted alice's message")
	}
	// A forged tombstone (bob's entry dropping alice's message) is ignored.
	bch := b.channel("#t")
	_, raw, err := bch.log.AppendDraft(ctx(t), mlog.Draft{Drop: []cid.Cid{cid.MustParse(secret.ID)}})
	if err != nil {
		t.Fatal(err)
	}
	if err := bch.publish(ctx(t), envelope{T: envEntry, B: raw}); err != nil {
		t.Fatal(err)
	}
	send(t, b, "#t", "after the forged tombstone")
	a.waitMsg("#t", "after the forged tombstone")
	if m, _ := a.st.Message(secret.ID); m.Kind != model.KindText {
		t.Fatalf("forged tombstone applied at alice: %+v", m)
	}
	if m, _ := b.st.Message(secret.ID); m.Kind != model.KindText || !hasBlock(t, b, payload) {
		t.Fatalf("forged tombstone applied at bob: %+v", m)
	}

	// Alice deletes both.
	if err := a.Delete(ctx(t), "#t", secret.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.Delete(ctx(t), "#t", fileMsg.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.Delete(ctx(t), "#t", secret.ID); err == nil {
		t.Fatal("deleted twice")
	}
	a.waitFor("own delete", isDeleted("#t", secret.ID))
	ev := b.waitFor("delete at bob", isDeleted("#t", secret.ID))
	if ev.Msg.Kind != model.KindDeleted || ev.Msg.Text != "" || ev.Msg.Author != a.SelfID() {
		t.Fatalf("placeholder %+v", ev.Msg)
	}
	b.waitFor("file delete at bob", isDeleted("#t", fileMsg.ID))
	for _, x := range []*tc{a, b} {
		m, err := x.st.Message(secret.ID)
		if err != nil || m.Kind != model.KindDeleted || m.Text != "" {
			t.Fatalf("%s: stored %+v %v", x.name, m, err)
		}
		if hasBlock(t, x, payload) {
			t.Fatalf("%s still has the payload", x.name)
		}
		if hasBlock(t, x, root) {
			t.Fatalf("%s still has the file", x.name)
		}
		h, _ := x.History("#t", 50, model.Cursor{})
		for _, m := range h {
			if strings.Contains(m.Text, "hunter2") {
				t.Fatalf("%s: history still has it", x.name)
			}
		}
	}
	if err := b.Get(ctx(t), "#t", fileMsg.File.CID, t.TempDir()); err == nil {
		t.Fatal("deleted file still downloadable")
	}

	// A newcomer syncs the history (walking through the retracted entries)
	// and never sees the deleted text.
	c := newTC(t, "carol", "")
	connect(t, c, a)
	connect(t, c, b)
	if err := c.Join(ctx(t), "#t", sec("k")); err != nil {
		t.Fatal(err)
	}
	c.waitPeers("#t", 1)
	send(t, a, "#t", "welcome carol")
	c.waitMsg("#t", "welcome carol")
	c.waitMsg("#t", "after the forged tombstone") // older history came through
	if c.has(func(ev Event) bool { return ev.Type == EvMessage && ev.Msg != nil && ev.Msg.ID == secret.ID }) {
		t.Fatal("carol got the deleted message")
	}
	if hasBlock(t, c, payload) {
		t.Fatal("carol fetched the deleted payload")
	}
}

func TestRekeyExclusion(t *testing.T) {
	a := newTC(t, "alice", "")
	b := newTC(t, "bob", "")
	e := newTC(t, "eve", "")
	connect(t, b, a)
	connect(t, e, a)
	connect(t, e, b)

	if err := a.Create(ctx(t), "#club"); err != nil {
		t.Fatal(err)
	}
	link := mustLink(t, a, "#club")
	for _, x := range []*tc{b, e} {
		if err := x.JoinLink(ctx(t), link); err != nil {
			t.Fatal(err)
		}
	}
	for _, x := range []*tc{a, b, e} {
		x.waitPeers("#club", 2)
	}
	// Everybody speaks once, so authors and age recipients are known.
	for _, x := range []*tc{a, b, e} {
		send(t, x, "#club", "old from "+x.name)
	}
	for _, x := range []*tc{a, b, e} {
		for _, y := range []*tc{a, b, e} {
			x.waitMsg("#club", "old from "+y.name)
		}
	}

	if _, err := a.Rekey(ctx(t), "#pub-none", nil); err == nil {
		t.Fatal("rekey of a channel not joined")
	}
	res, err := a.Rekey(ctx(t), "#club", []string{"eve"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Epoch != 1 || len(res.Sent) != 1 || !strings.HasPrefix(res.Sent[0], "bob·") ||
		len(res.Removed) != 1 || !strings.HasPrefix(res.Removed[0], "eve·") || len(res.NoKey) != 0 {
		t.Fatalf("rekey result %+v", res)
	}
	isRekey := func(ev Event) bool {
		return ev.Type == EvMessage && ev.Buffer == "#club" && ev.Msg != nil && ev.Msg.Kind == model.KindRekey
	}
	if m := b.waitFor("rekey at bob", isRekey).Msg; !strings.Contains(m.Text, "epoch 1") || !strings.Contains(m.Text, "eve·") {
		t.Fatalf("rekey line %q", m.Text)
	}
	if m := e.waitFor("rekey at eve", isRekey).Msg; !strings.Contains(m.Text, "you did not get the new key") {
		t.Fatalf("eve's rekey line %q", m.Text)
	}
	e.waitFor("lockout notice", func(ev Event) bool {
		return ev.Type == EvError && ev.Buffer == "#club" && strings.Contains(ev.Text, "without you")
	})

	// alice and bob go on.
	send(t, a, "#club", "new from alice")
	b.waitMsg("#club", "new from alice")
	send(t, b, "#club", "new from bob")
	a.waitMsg("#club", "new from bob")
	for _, x := range []*tc{a, b} {
		if cur := x.channel("#club").current(); cur.epoch != 1 {
			t.Fatalf("%s at epoch %d", x.name, cur.epoch)
		}
	}

	// eve can no longer send, and an entry forced out with the old key is
	// dropped by the others.
	if err := e.Send(ctx(t), "#club", model.KindText, "can you hear me"); err == nil ||
		!strings.Contains(err.Error(), "new key") {
		t.Fatalf("eve's send: %v", err)
	}
	ech := e.channel("#club")
	if _, err := ech.sendWith(ctx(t), e.body(model.KindText, "sneaky old-key message"), ech.keysFor(0)[0], nil); err != nil {
		t.Fatal(err)
	}
	send(t, b, "#club", "marker after sneaky")
	a.waitMsg("#club", "marker after sneaky")
	time.Sleep(2 * time.Second) // heads sync round
	for _, x := range []*tc{a, b} {
		if x.has(isMsg("#club", "sneaky old-key message")) {
			t.Fatalf("%s accepted eve's old-key message", x.name)
		}
	}
	// eve never reads the new messages; everybody keeps the old ones.
	for _, txt := range []string{"new from alice", "new from bob", "marker after sneaky"} {
		if e.has(isMsg("#club", txt)) {
			t.Fatalf("eve read %q", txt)
		}
	}
	for _, x := range []*tc{a, b, e} {
		h, err := x.History("#club", 100, model.Cursor{})
		if err != nil {
			t.Fatal(err)
		}
		var texts []string
		for _, m := range h {
			texts = append(texts, m.Text)
		}
		for _, y := range []*tc{a, b, e} {
			if !slices.Contains(texts, "old from "+y.name) {
				t.Fatalf("%s lost %q: %v", x.name, "old from "+y.name, texts)
			}
		}
	}

	// Links made now carry the current epoch: a newcomer reads new messages.
	inv, err := invite.Parse(mustLink(t, a, "#club"))
	if err != nil || inv.Epoch != 1 || inv.EpochKey == "" {
		t.Fatalf("link after rekey: %+v %v", inv, err)
	}
	d := newTC(t, "dave", "")
	connect(t, d, a)
	connect(t, d, b)
	if err := a.Invite(ctx(t), d.SelfID(), "#club"); err != nil { // k= DM (dave's age key unknown)
		t.Fatal(err)
	}
	sealed := d.waitFor("invite", func(ev Event) bool {
		return ev.Type == EvMessage && ev.Msg != nil && ev.Msg.Kind == model.KindInvite
	}).Msg.Text
	if err := d.JoinLink(ctx(t), sealed); err != nil {
		t.Fatal(err)
	}
	d.waitPeers("#club", 1)
	d.waitMsg("#club", "new from alice") // epoch 1 history
	send(t, a, "#club", "welcome dave")
	d.waitMsg("#club", "welcome dave")
	send(t, d, "#club", "hi from dave")
	b.waitMsg("#club", "hi from dave")
	time.Sleep(time.Second)
	if e.has(isMsg("#club", "hi from dave")) || e.has(isMsg("#club", "welcome dave")) {
		t.Fatal("eve read dave's conversation")
	}
	// dave holds the base secret too, so he reads the rekey entry: he is
	// not told he was left out, and he drops eve's late old-key message.
	if d.has(func(ev Event) bool { return ev.Type == EvError && strings.Contains(ev.Text, "without you") }) {
		t.Fatalf("dave told he was left out:\n%s", d.dump())
	}
	if d.has(isMsg("#club", "sneaky old-key message")) {
		t.Fatal("dave accepted eve's old-key message")
	}

	// Epoch keys survive a restart.
	dir := b.dir
	b.close()
	b2 := newTC(t, "bob", dir)
	connect(t, b2, a)
	b2.waitPeers("#club", 1)
	send(t, b2, "#club", "bob is back")
	a.waitMsg("#club", "bob is back")
	if cur := b2.channel("#club").current(); cur.epoch != 1 {
		t.Fatalf("bob after restart at epoch %d", cur.epoch)
	}
}

// mustLink is the plain (k=) invite of a joined channel, as an invite DM
// carries it (it is never shown to the user).
func mustLink(t *testing.T, x *tc, ch string) string {
	t.Helper()
	c := x.channel(ch)
	if c == nil {
		t.Fatalf("not in %s", ch)
	}
	return c.plainInvite().String()
}

// TestUndecryptedLater: entries of an epoch whose key arrives later (here:
// the key is withheld, then learned) are processed once it is learned.
func TestUndecryptedLater(t *testing.T) {
	a := newTC(t, "alice", "")
	b := newTC(t, "bob", "")
	connect(t, b, a)
	for _, x := range []*tc{a, b} {
		if err := x.Join(ctx(t), "#u", sec("base")); err != nil {
			t.Fatal(err)
		}
	}
	a.waitPeers("#u", 1)
	// alice switches to epoch 5 out of band (as if bob had missed it).
	ach := a.channel("#u")
	ach.learnKey(storeKey(5, "fifth"), nil)
	send(t, a, "#u", "in epoch five")
	time.Sleep(2 * time.Second)
	if b.has(isMsg("#u", "in epoch five")) {
		t.Fatal("bob read an epoch he has no key for")
	}
	more := b.channel("#u").learnKey(storeKey(5, "fifth"), nil)
	if len(more) != 1 {
		t.Fatalf("remembered %d entries", len(more))
	}
	b.channel("#u").process(more)
	b.waitMsg("#u", "in epoch five")
}

func storeKey(epoch uint64, secret string) store.EpochKey {
	return store.EpochKey{Epoch: epoch, Secret: secret}
}
