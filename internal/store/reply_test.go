package store

import (
	"testing"
	"time"

	"github.com/thegriglat/meshirc/internal/model"
)

func TestReplyQuotes(t *testing.T) {
	s, _ := openTemp(t)
	t0 := time.Unix(1000, 0).UTC()
	msgs := []model.Message{
		{ID: "a", Buffer: "#c", Author: "pa", Nick: "alice", Kind: model.KindText, Text: "question", TS: t0, Clock: 1},
		{ID: "b", Buffer: "#c", Author: "pb", Nick: "bob", Kind: model.KindText, Text: "answer", TS: t0, Clock: 2, Reply: "a"},
		{ID: "c", Buffer: "#c", Author: "pb", Nick: "bob", Kind: model.KindText, Text: "to nothing", TS: t0, Clock: 3, Reply: "gone"},
		{ID: "d", Buffer: "#other", Author: "pb", Nick: "bob", Kind: model.KindText, Text: "other buffer", TS: t0, Clock: 4, Reply: "a"},
	}
	for _, m := range msgs {
		if _, err := s.AddMessage(m); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Messages("#c", 0, model.Cursor{})
	if err != nil || len(got) != 3 {
		t.Fatalf("%v %v", got, err)
	}
	if got[0].Reply != "" || got[0].Quote != nil {
		t.Fatalf("plain message %+v", got[0])
	}
	if q := got[1].Quote; got[1].Reply != "a" || q == nil || q.Nick != "alice" || q.Author != "pa" || q.Text != "question" {
		t.Fatalf("reply %+v quote %+v", got[1], q)
	}
	if got[2].Reply != "gone" || got[2].Quote != nil {
		t.Fatalf("reply to an unknown message %+v", got[2])
	}
	// quotes never cross buffers
	if o, _ := s.Messages("#other", 0, model.Cursor{}); len(o) != 1 || o[0].Quote != nil {
		t.Fatalf("other %+v", o)
	}
	// a retracted original is quoted as deleted
	if _, ok, err := s.HideMessage("a", "pa"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if q, ok, err := s.Quote("#c", "a"); err != nil || !ok || q.Kind != model.KindDeleted || q.Text != "" {
		t.Fatalf("%+v %v %v", q, ok, err)
	}
}
