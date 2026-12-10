package tui

import (
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/thegriglat/meshirc/internal/model"
)

// order returns the buffer as "id" for messages and "!text" for other lines.
func order(b *buffer) string {
	var out []string
	for _, it := range b.items {
		if it.kind == itemMsg {
			out = append(out, it.msg.ID)
		} else {
			out = append(out, "!"+it.text)
		}
	}
	return strings.Join(out, " ")
}

func TestInsertOrdersByLamportClock(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	// The author of "answer" has a clock 10 minutes behind: by wall clock it
	// would land above the question it answers.
	msgs := []model.Message{
		{ID: "q", Clock: 1, TS: at(0)},
		{ID: "answer", Clock: 2, TS: at(-600)},
		{ID: "c2", Clock: 2, TS: at(5)}, // concurrent with answer, later TS
		{ID: "late", Clock: 3, TS: at(1)},
		{ID: "x4a", Clock: 4, TS: at(9)},
		{ID: "x4b", Clock: 4, TS: at(9)}, // full tie on clock+TS: by ID
	}
	want := "q answer c2 late x4a x4b"
	for seed := range uint64(50) {
		r := rand.New(rand.NewPCG(seed, 1))
		b := newBuffer("#c", "#c")
		for _, i := range r.Perm(len(msgs)) {
			b.addMessage(msgs[i], "me")
		}
		if got := order(b); got != want {
			t.Fatalf("seed %d: %q, want %q", seed, got, want)
		}
		if c := b.oldestCursor(); c != msgs[0].Cursor() {
			t.Fatalf("oldestCursor = %+v", c)
		}
	}
	if c := newBuffer("#e", "#e").oldestCursor(); c.Compare(model.Cursor{Clock: 1 << 62}) <= 0 {
		t.Fatalf("empty buffer cursor %+v must sort after everything", c)
	}
}

func TestInsertNoticesBetweenMessages(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	b := newBuffer("#c", "#c")
	b.addMessage(model.Message{ID: "m1", Clock: 1, TS: at(10)}, "me")
	b.insert(&item{kind: itemNotice, ts: at(11), text: "n11"})
	b.insert(&item{kind: itemNotice, ts: at(20), text: "n20"})
	// Lines without a clock are appended, even after a message whose
	// (skewed) TS is later.
	b.addMessage(model.Message{ID: "m5", Clock: 5, TS: at(100)}, "me")
	b.insert(&item{kind: itemNotice, ts: at(30), text: "n30"})
	if got, want := order(b), "m1 !n11 !n20 m5 !n30"; got != want {
		t.Fatalf("%q, want %q", got, want)
	}
	// A message between m1 and m5 by clock goes among the lines there by
	// TS, but never crosses a message it sorts after or before.
	b.addMessage(model.Message{ID: "m2", Clock: 2, TS: at(15)}, "me")
	b.addMessage(model.Message{ID: "m3", Clock: 3, TS: at(0)}, "me")   // TS before m1 and m2
	b.addMessage(model.Message{ID: "m4", Clock: 4, TS: at(500)}, "me") // TS after m5
	b.addMessage(model.Message{ID: "m0", Clock: 0, TS: at(999)}, "me")
	if got, want := order(b), "m0 m1 !n11 m2 m3 !n20 m4 m5 !n30"; got != want {
		t.Fatalf("%q, want %q", got, want)
	}
}
