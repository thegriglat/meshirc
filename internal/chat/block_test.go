package chat

import (
	"strings"
	"testing"

	"github.com/thegriglat/meshirc/internal/model"
)

func isBlock(buffer, text string) func(Event) bool {
	return func(ev Event) bool {
		return ev.Type == EvMessage && ev.Buffer == buffer && ev.Msg != nil &&
			ev.Msg.Kind == model.KindBlock && ev.Msg.Text == text
	}
}

func TestBlocks(t *testing.T) {
	a := newTC(t, "alice", "")
	b := newTC(t, "bob", "")
	connect(t, b, a)
	for _, x := range []*tc{a, b} {
		if err := x.Join(ctx(t), "#art", ""); err != nil {
			t.Fatal(err)
		}
	}
	a.waitPeers("#art", 1)
	b.waitPeers("#art", 1)

	// Normalized on the way out: tabs expanded, CRLF, trailing blank lines.
	art := " /\\_/\\\r\n( o.o )\r\n\t> ^ <\n\n"
	want := " /\\_/\\\n( o.o )\n        > ^ <"
	if err := a.Send(ctx(t), "#art", model.KindBlock, art); err != nil {
		t.Fatal(err)
	}
	if m := a.waitFor("own block", isBlock("#art", want)).Msg; !m.Mine {
		t.Fatal("own block not Mine")
	}
	if m := b.waitFor("block", isBlock("#art", want)).Msg; m.Nick != "alice" || m.Mine {
		t.Fatalf("bob got %+v", m)
	}

	// Limits on sending.
	for _, bad := range []string{"", " \n\t", strings.Repeat("x\n", model.MaxBlockLines+1),
		strings.Repeat("w", model.MaxBlockCols+1)} {
		if err := a.Send(ctx(t), "#art", model.KindBlock, bad); err == nil {
			t.Errorf("block of %d bytes accepted", len(bad))
		}
	}

	// A peer that skips the checks: the receiver cuts the block down.
	huge := strings.Repeat(strings.Repeat("z", 200)+"\n", 60)
	if err := a.channel("#art").send(ctx(t), a.body(model.KindBlock, huge)); err != nil {
		t.Fatal(err)
	}
	clipped := strings.TrimSuffix(strings.Repeat(strings.Repeat("z", model.MaxBlockCols)+"\n", model.MaxBlockLines), "\n")
	b.waitFor("clipped block", isBlock("#art", clipped))

	// DMs carry blocks too.
	if err := a.Send(ctx(t), "@"+b.SelfID(), model.KindBlock, "a\n b\n  c"); err != nil {
		t.Fatal(err)
	}
	b.waitFor("dm block", isBlock("@"+a.SelfID(), "a\n b\n  c"))
}
