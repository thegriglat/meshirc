package model

import (
	"slices"
	"testing"
	"time"
)

func TestCursorOrder(t *testing.T) {
	t0 := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	// Sorted: the Lamport clock wins over wall clocks, then TS, then ID.
	want := []Cursor{
		{},
		{Clock: 0, TS: t0, ID: "dm"},
		{Clock: 1, TS: t0.Add(time.Hour), ID: "a"},
		{Clock: 2, TS: t0, ID: "b"}, // reply from an author whose clock is behind
		{Clock: 2, TS: t0, ID: "c"},
		{Clock: 2, TS: t0.Add(time.Second), ID: "a"},
		{Clock: 3, TS: time.Time{}, ID: ""},
	}
	for i := range want {
		for j := range want {
			got := want[i].Compare(want[j])
			exp := 0
			if i < j {
				exp = -1
			} else if i > j {
				exp = 1
			}
			if got != exp {
				t.Errorf("Compare(%d, %d) = %d, want %d", i, j, got, exp)
			}
		}
	}
	shuffled := []Cursor{want[4], want[6], want[0], want[2], want[5], want[1], want[3]}
	slices.SortFunc(shuffled, Cursor.Compare)
	if !slices.Equal(shuffled, want) {
		t.Fatalf("sorted = %v", shuffled)
	}
	if !(Cursor{}).IsZero() || want[1].IsZero() || (Cursor{Clock: 1}).IsZero() {
		t.Fatal("IsZero")
	}
	m := Message{ID: "x", TS: t0, Clock: 7}
	if m.Cursor() != (Cursor{Clock: 7, TS: t0, ID: "x"}) {
		t.Fatal("Message.Cursor")
	}
}
