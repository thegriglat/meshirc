package tui

import (
	"slices"
	"strings"
	"testing"

	"github.com/thegriglat/meshirc/internal/model"
)

func TestParseModerationCommands(t *testing.T) {
	for line, want := range map[string]Command{
		"/delete":                {Kind: CmdDelete, N: 1},
		"/del 3":                 {Kind: CmdDelete, N: 3},
		"/rekey":                 {Kind: CmdRekey, Nicks: []string{}},
		"/rekey eve":             {Kind: CmdRekey, Nicks: []string{"eve"}},
		"/rekey #room eve mal·1": {Kind: CmdRekey, Channel: "#room", Nicks: []string{"eve", "mal·1"}},
	} {
		got, err := ParseCommand(line)
		if err != nil || got.Kind != want.Kind || got.N != want.N || got.Channel != want.Channel ||
			!slices.Equal(got.Nicks, want.Nicks) {
			t.Errorf("%q: %+v %v", line, got, err)
		}
	}
	for _, bad := range []string{"/delete 0", "/delete x", "/delete 1 2"} {
		if _, err := ParseCommand(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestDeleteAndRekey(t *testing.T) {
	m, fb := setupDemo(t, 0)
	enter(m, "/create room")
	pump(m, fb)
	enter(m, "first")
	enter(m, "second")
	pump(m, fb)
	fb.Inject(model.Message{Buffer: "#room", Author: FakeAliceID, Nick: "alice", Text: "alice's"})
	pump(m, fb)

	enter(m, "/delete")
	pump(m, fb)
	txt := bufText(m, m.current())
	if !strings.Contains(txt, "first") || strings.Contains(txt, "second") || !strings.Contains(txt, deletedText) ||
		!strings.Contains(txt, "alice's") {
		t.Fatalf("/delete:\n%s", txt)
	}
	// the next /delete takes the previous own message (deleted ones skipped)
	enter(m, "/delete")
	pump(m, fb)
	if txt := bufText(m, m.current()); strings.Contains(txt, "first") || strings.Count(txt, deletedText) != 2 {
		t.Fatalf("second /delete:\n%s", txt)
	}
	enter(m, "/delete")
	if !strings.Contains(bufText(m, m.current()), "no message of yours") {
		t.Fatal("nothing left to delete")
	}
	// History reload shows the placeholder too.
	hist, _ := fb.History("#room", 0, model.Cursor{})
	if hist[1].Kind != model.KindDeleted {
		t.Fatalf("history: %+v", hist)
	}

	enter(m, "/rekey alice")
	pump(m, fb)
	if txt := bufText(m, m.current()); !strings.Contains(txt, "new key for #room (epoch") ||
		!strings.Contains(txt, "removed: alice·a11c") {
		t.Fatalf("/rekey:\n%s", txt)
	}
	if !slices.Contains(fb.Calls, "Rekey #room alice") {
		t.Fatalf("calls %v", fb.Calls)
	}
}
