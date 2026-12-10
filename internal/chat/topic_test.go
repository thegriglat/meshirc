package chat

import (
	"strings"
	"testing"
	"time"

	"github.com/thegriglat/meshirc/internal/model"
)

func isTopic(buffer, text string) func(Event) bool {
	return func(ev Event) bool {
		return ev.Type == EvTopic && ev.Buffer == buffer && ev.Msg != nil && ev.Msg.Text == text
	}
}

// waitTopic waits for EvTopic with text and checks Topic agrees.
func (x *tc) waitTopic(buffer, text, nick string) model.Message {
	x.t.Helper()
	ev := x.waitFor("topic "+text, isTopic(buffer, text))
	if ev.Msg.Nick != nick || ev.Msg.Kind != model.KindTopic {
		x.t.Fatalf("%s: topic event %+v, want nick %s", x.name, ev.Msg, nick)
	}
	return *ev.Msg
}

func (x *tc) checkTopic(buffer, text, nick string) {
	x.t.Helper()
	got, ok := x.Topic(buffer)
	if !ok || got.Text != text || got.Nick != nick {
		x.t.Fatalf("%s: Topic(%s) = %+v %v, want %q by %s", x.name, buffer, got, ok, text, nick)
	}
}

func TestTopic(t *testing.T) {
	a := newTC(t, "alice", "")
	b := newTC(t, "bob", "")
	connect(t, b, a)
	for _, x := range []*tc{a, b} {
		if err := x.Join(ctx(t), "#t", sec("topic")); err != nil {
			t.Fatal(err)
		}
	}
	a.waitPeers("#t", 1)
	b.waitPeers("#t", 1)
	if _, ok := a.Topic("#t"); ok {
		t.Fatal("topic before any was set")
	}

	// alice sets it: both see the timeline line and the new topic.
	if err := a.SetTopic(ctx(t), "#t", "  first topic  "); err != nil {
		t.Fatal(err)
	}
	a.waitTopic("#t", "first topic", "alice")
	if m := a.waitMsg("#t", "first topic"); m.Kind != model.KindTopic || !m.Mine {
		t.Fatalf("own topic line %+v", m)
	}
	got := b.waitTopic("#t", "first topic", "alice")
	if got.Author != a.SelfID() || got.Clock == 0 || got.Mine {
		t.Fatalf("bob's topic %+v", got)
	}
	if m := b.waitMsg("#t", "first topic"); m.Kind != model.KindTopic {
		t.Fatalf("topic line kind %q", m.Kind)
	}
	b.checkTopic("#t", "first topic", "alice")

	// anyone may change it; the newest wins everywhere.
	if err := b.SetTopic(ctx(t), "#t", "second"); err != nil {
		t.Fatal(err)
	}
	a.waitTopic("#t", "second", "bob")
	if err := a.SetTopic(ctx(t), "#t", "third"); err != nil {
		t.Fatal(err)
	}
	b.waitTopic("#t", "third", "alice")
	a.checkTopic("#t", "third", "alice")

	// errors
	if err := a.SetTopic(ctx(t), "#nope", "x"); err == nil {
		t.Fatal("topic of a channel not joined")
	}
	if err := a.SetTopic(ctx(t), "#t", strings.Repeat("x", MaxTopicLen+1)); err == nil {
		t.Fatal("overlong topic accepted")
	}
	if err := a.Send(ctx(t), "#t", model.KindTopic, "sneaky"); err == nil {
		t.Fatal("Send accepted kind topic")
	}
	if _, ok := a.Topic("@" + b.SelfID()); ok {
		t.Fatal("DM has a topic")
	}

	// carol joins later: catching up the history (entries in any order)
	// ends with the newest topic, and never flips back to an older one.
	cdir := t.TempDir()
	c := newTC(t, "carol", cdir)
	connect(t, c, a)
	if err := c.Join(ctx(t), "#t", sec("topic")); err != nil {
		t.Fatal(err)
	}
	c.waitTopic("#t", "third", "alice")
	for _, s := range []string{"first topic", "second", "third"} {
		c.waitMsg("#t", s)
	}
	c.checkTopic("#t", "third", "alice")
	last := -1
	c.mu.Lock()
	for i, ev := range c.evs {
		if ev.Type == EvTopic {
			last = i
		}
	}
	if last < 0 || c.evs[last].Msg.Text != "third" {
		c.mu.Unlock()
		t.Fatalf("last topic event of carol is not the newest:\n%s", c.dump())
	}
	c.mu.Unlock()

	// an older topic entry handled late changes nothing
	ch := c.channel("#t")
	old := model.Message{ID: "old", Buffer: "#t", Author: b.SelfID(), Nick: "bob",
		Kind: model.KindTopic, Text: "stale", TS: time.Now(), Clock: 1}
	ch.noteTopic(old)
	c.checkTopic("#t", "third", "alice")

	// cleared topic
	if err := b.SetTopic(ctx(t), "#t", ""); err != nil {
		t.Fatal(err)
	}
	c.waitTopic("#t", "", "bob")
	c.checkTopic("#t", "", "bob")

	// carol restarts: the topic is there before any network traffic
	c.close()
	if err := a.SetTopic(ctx(t), "#t", "while you were away"); err != nil {
		t.Fatal(err)
	}
	c2 := newTC(t, "", cdir)
	c2.waitFor("rejoined", func(ev Event) bool { return ev.Type == EvJoined && ev.Buffer == "#t" })
	c2.checkTopic("#t", "", "bob")
	connect(t, c2, a)
	c2.waitTopic("#t", "while you were away", "alice")
	c2.checkTopic("#t", "while you were away", "alice")
}

func TestTopicRetracted(t *testing.T) {
	a := newTC(t, "alice", "")
	if err := a.Join(ctx(t), "#r", ""); err != nil {
		t.Fatal(err)
	}
	if err := a.SetTopic(ctx(t), "#r", "one"); err != nil {
		t.Fatal(err)
	}
	if err := a.SetTopic(ctx(t), "#r", "two"); err != nil {
		t.Fatal(err)
	}
	a.waitTopic("#r", "two", "alice")
	two, _ := a.Topic("#r")
	// a tombstone on the newest topic entry (another client could send
	// one) makes the previous topic current again
	a.channel("#r").applyTombstone(two.ID, a.SelfID())
	a.checkTopic("#r", "one", "alice")
	a.waitFor("deleted", func(ev Event) bool { return ev.Type == EvDeleted && ev.Msg != nil && ev.Msg.ID == two.ID })
	a.mu.Lock()
	var texts []string
	for _, ev := range a.evs {
		if ev.Type == EvTopic {
			texts = append(texts, ev.Msg.Text)
		}
	}
	a.mu.Unlock()
	if strings.Join(texts, ",") != "one,two,one" {
		t.Fatalf("topic events %v", texts)
	}
}

func TestQuery(t *testing.T) {
	a := newTC(t, "alice", "")
	b := newTC(t, "bob", "")
	connect(t, b, a)
	for _, x := range []*tc{a, b} {
		if err := x.Join(ctx(t), "#q", ""); err != nil {
			t.Fatal(err)
		}
	}
	a.waitPeers("#q", 1)
	send(t, b, "#q", "hi")
	a.waitMsg("#q", "hi")
	buf, err := a.Query("bob")
	if err != nil || buf != model.DMBuffer(b.SelfID()) {
		t.Fatalf("Query(bob) = %q, %v", buf, err)
	}
	a.waitFor("DM opened", func(ev Event) bool { return ev.Type == EvDMOpened && ev.Buffer == buf })
	if buf2, err := a.Query(b.SelfID()); err != nil || buf2 != buf {
		t.Fatalf("Query(peerID) = %q, %v", buf2, err)
	}
	if _, err := a.Query("nobody"); err == nil {
		t.Fatal("unknown nick resolved")
	}
	if _, err := a.Query(a.SelfID()); err == nil {
		t.Fatal("query to self")
	}
	if b.has(func(ev Event) bool { return ev.Type == EvMessage && strings.HasPrefix(ev.Buffer, "@") }) {
		t.Fatal("Query sent something")
	}
}
