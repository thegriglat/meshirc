package chat

import (
	"encoding/json"
	"testing"

	"github.com/thegriglat/meshirc/internal/model"
)

func TestReply(t *testing.T) {
	a := newTC(t, "alice", "")
	b := newTC(t, "bob", "")
	connect(t, b, a)
	for _, x := range []*tc{a, b} {
		if err := x.Join(ctx(t), "#r", sec("reply")); err != nil {
			t.Fatal(err)
		}
	}
	a.waitPeers("#r", 1)
	b.waitPeers("#r", 1)

	if err := a.Send(ctx(t), "#r", model.KindText, "release on friday"); err != nil {
		t.Fatal(err)
	}
	orig := b.waitMsg("#r", "release on friday")

	if err := b.Reply(ctx(t), "#r", orig.ID, "ok, files on thursday"); err != nil {
		t.Fatal(err)
	}
	own := b.waitMsg("#r", "ok, files on thursday")
	got := a.waitMsg("#r", "ok, files on thursday")
	for _, m := range []*model.Message{own, got} {
		if m.Reply != orig.ID || m.Quote == nil || m.Quote.Nick != "alice" ||
			m.Quote.Text != "release on friday" || m.Quote.Author != a.SelfID() {
			t.Fatalf("reply %+v quote %+v", m, m.Quote)
		}
	}
	// the cache keeps the link and fills the quote on load
	hist, err := a.History("#r", 0, model.Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	last := hist[len(hist)-1]
	if last.Reply != orig.ID || last.Quote == nil || last.Quote.Text != "release on friday" {
		t.Fatalf("history %+v", last)
	}

	// a reply field that is not a CID is dropped, the message stays
	body := b.body(model.KindText, "odd reply")
	body.Reply = "not-a-cid"
	if err := b.channel("#r").send(ctx(t), body); err != nil {
		t.Fatal(err)
	}
	if m := a.waitMsg("#r", "odd reply"); m.Reply != "" || m.Quote != nil {
		t.Fatalf("bad reply kept: %+v", m)
	}

	// errors
	if err := b.Reply(ctx(t), "#r", "bafynothere", "x"); err == nil {
		t.Fatal("reply to an unknown message")
	}
	if err := b.Reply(ctx(t), model.DMBuffer(a.SelfID()), orig.ID, "x"); err == nil {
		t.Fatal("reply in a DM")
	}
	if err := b.Reply(ctx(t), "#r", orig.ID, "  "); err == nil {
		t.Fatal("empty reply")
	}
}

// Bodies without the field (older clients) and with it decode both ways.
func TestReplyWire(t *testing.T) {
	var b model.Body
	if err := json.Unmarshal([]byte(`{"kind":"text","nick":"x","text":"hi","ts":"2026-01-01T00:00:00Z"}`), &b); err != nil || b.Reply != "" {
		t.Fatalf("%+v %v", b, err)
	}
	out, _ := json.Marshal(model.Body{Kind: model.KindText, Text: "hi"})
	if string(out) != `{"kind":"text","nick":"","text":"hi","ts":"0001-01-01T00:00:00Z"}` {
		t.Fatalf("plain body changed on the wire: %s", out)
	}
}
