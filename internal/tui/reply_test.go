package tui

import (
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/thegriglat/meshirc/internal/chat"
	"github.com/thegriglat/meshirc/internal/model"
)

func TestParseReply(t *testing.T) {
	for in, want := range map[string]Command{
		"/reply alice  hi there ": {Kind: CmdReply, Target: "alice", Text: "hi there"},
		"/re bob~2 yes":           {Kind: CmdReply, Target: "bob~2", Text: "yes"},
	} {
		got, err := ParseCommand(in)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %+v %v", in, got, err)
		}
	}
	for _, in := range []string{"/reply", "/reply alice", "/reply alice   "} {
		if _, err := ParseCommand(in); err == nil || !strings.Contains(err.Error(), "usage: /reply") {
			t.Errorf("%q: %v", in, err)
		}
	}
}

// lastOf returns the newest message of nick in b.
func lastOf(t *testing.T, b *buffer, nick string, n int) *model.Message {
	t.Helper()
	it := b.lastFrom(nick, n)
	if it == nil {
		t.Fatalf("no message %d of %s", n, nick)
	}
	return it.msg
}

func TestReplyCommand(t *testing.T) {
	m, fb := setupDemo(t, 6)
	demo := mustBuf(t, m, "#demo")
	m.focusName("#demo")
	target := lastOf(t, demo, "alice", 1)

	enter(m, "/reply ALICE sounds good")
	pump(m, fb)
	if got, want := fb.Calls[len(fb.Calls)-1], "Reply #demo "+target.ID+" sounds good"; got != want {
		t.Fatalf("call %q, want %q", got, want)
	}
	quote := "↳ alice: " + strings.Join(strings.Fields(target.Text), " ")
	lines := strings.Split(bufText(m, demo), "\n")
	at := -1
	for i, l := range lines {
		if strings.Contains(l, "sounds good") {
			at = i
		}
	}
	if at < 1 || !strings.Contains(lines[at-1], quote[:min(len(quote), 20)]) {
		t.Fatalf("no quote above the reply:\n%s", strings.Join(lines, "\n"))
	}
	col := func(l, sub string) int { return lipgloss.Width(l[:max(strings.Index(l, sub), 0)]) }
	if col(lines[at-1], "│ ↳") != col(lines[at], "│ sounds") {
		t.Fatalf("quote not in the body column:\n%s\n%s", lines[at-1], lines[at])
	}

	// the N-th newest and nick·abcd forms
	second := lastOf(t, demo, "alice", 2)
	enter(m, "/reply alice~2 earlier")
	pump(m, fb)
	if got := fb.Calls[len(fb.Calls)-1]; got != "Reply #demo "+second.ID+" earlier" {
		t.Fatalf("call %q", got)
	}
	enter(m, "/reply alice·a11c again")
	pump(m, fb)
	if got := fb.Calls[len(fb.Calls)-1]; got != "Reply #demo "+target.ID+" again" {
		t.Fatalf("call %q", got)
	}

	// the original is retracted: the quote follows
	del := *target
	send(m, eventMsg{chat.Event{Type: chat.EvDeleted, Buffer: "#demo", Msg: &del}})
	if s := bufText(m, demo); !strings.Contains(s, "↳ alice: message deleted") {
		t.Fatalf("deleted quote:\n%s", s)
	}

	// a reply to a message not loaded here uses the cached quote, or says so
	for i, q := range []*model.Quote{{Author: FakeBobID, Nick: "bob", Kind: model.KindText, Text: "old\nnews"}, nil} {
		r := model.Message{ID: "r" + string(rune('0'+i)), Buffer: "#demo", Author: FakeBobID, Nick: "bob",
			Kind: model.KindText, Text: "late reply", Clock: 99, Reply: "nothere", Quote: q}
		send(m, eventMsg{chat.Event{Type: chat.EvMessage, Buffer: "#demo", Msg: &r}})
	}
	s := bufText(m, demo)
	if !strings.Contains(s, "↳ bob: old news") || !strings.Contains(s, "↳ earlier message") {
		t.Fatalf("cached quotes:\n%s", s)
	}

	// errors
	enter(m, "/reply nobody hi")
	if s := bufText(m, demo); !strings.Contains(s, "no message of nobody here to reply to") {
		t.Fatalf("unknown nick:\n%s", s)
	}
	m.focus(0)
	enter(m, "/reply alice hi")
	if s := bufText(m, m.status()); !strings.Contains(s, "/reply works in a channel buffer") {
		t.Fatalf("status:\n%s", s)
	}

	// every size still fits
	m.focusName("#demo")
	for _, sz := range [][2]int{{1, 1}, {10, 3}, {30, 5}, {49, 8}, {50, 8}, {80, 24}, {200, 10}} {
		send(m, tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		checkView(t, m, sz[0], sz[1])
	}
}

func TestInviteByPeerID(t *testing.T) {
	// A peer ID, and an old ID card (compat: only its peer ID is used).
	for _, target := range []string{FakeBobID, "meshirc://id/" + FakeBobID + "?age=age1bob"} {
		m, fb := setupDemo(t, 0)
		m.focusName("#demo")
		enter(m, "/invite "+target)
		pump(m, fb)
		if s := bufText(m, mustBuf(t, m, "#demo")); !strings.Contains(s, "invited bob·b0b0 to #demo") {
			t.Fatalf("%s: timeline:\n%s", target, s)
		}
		if got := fb.Calls[len(fb.Calls)-1]; !strings.HasPrefix(got, "Msg "+FakeBobID+" meshirc://join/demo") {
			t.Fatalf("%s: call %q", target, got)
		}
	}
}
