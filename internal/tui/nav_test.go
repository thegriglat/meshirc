package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/thegriglat/meshirc/internal/chat"
	"github.com/thegriglat/meshirc/internal/model"
)

func TestNextActive(t *testing.T) {
	m, fb := setupDemo(t, 0)
	manyChannels(t, m, fb, 3) // status #demo #random #c00 #c01 #c02
	m.focus(0)
	for _, b := range m.buffers {
		b.unread, b.highlight, b.activity = 0, false, false
	}
	// nothing new
	send(m, key(tea.KeyCtrlX))
	if m.cur != 0 || !strings.Contains(stripANSI(m.statusBar(m.width)), "no unread buffers") {
		t.Fatalf("idle: cur %d status %q", m.cur, stripANSI(m.statusBar(m.width)))
	}
	typeKeys(m, "x") // the hint goes with the next key
	if strings.Contains(stripANSI(m.statusBar(m.width)), "no unread") {
		t.Fatal("flash stays")
	}
	m.input.SetValue("")

	name := func() string { return m.current().name }
	fb.Inject(model.Message{Buffer: "#c00", Author: FakeBobID, Nick: "bob", Text: "plain"})
	fb.Inject(model.Message{Buffer: "#c02", Author: FakeBobID, Nick: "bob", Text: "hey me, look"})
	send(m, eventMsg{chat.Event{Type: chat.EvNotice, Buffer: "#demo", Text: "notice"}})
	pump(m, fb)
	send(m, key(tea.KeyCtrlX)) // mention first
	if name() != "#c02" {
		t.Fatalf("1st: %s", name())
	}
	send(m, alt('a')) // then unread
	if name() != "#c00" {
		t.Fatalf("2nd: %s", name())
	}
	send(m, key(tea.KeyCtrlX)) // then activity
	if name() != "#demo" {
		t.Fatalf("3rd: %s", name())
	}
	send(m, key(tea.KeyCtrlX))
	if name() != "#demo" {
		t.Fatalf("4th: %s", name())
	}
	// cyclic order among equals: after the current one
	fb.Inject(model.Message{Buffer: "#random", Author: FakeBobID, Nick: "bob", Text: "a"})
	fb.Inject(model.Message{Buffer: "#c01", Author: FakeBobID, Nick: "bob", Text: "b"})
	pump(m, fb)
	m.focusName("#c00")
	send(m, key(tea.KeyCtrlX))
	if name() != "#c01" {
		t.Fatalf("cyclic: %s", name())
	}
	send(m, key(tea.KeyCtrlX))
	if name() != "#random" {
		t.Fatalf("wrap: %s", name())
	}
}

func TestBufferCommand(t *testing.T) {
	m, fb := setupDemo(t, 0)
	fb.Inject(model.Message{Buffer: model.DMBuffer(FakeBobID), Author: FakeBobID, Nick: "bob", Text: "hi"})
	pump(m, fb)
	for _, c := range []struct{ in, want string }{
		{"/2", "#demo"}, {"/3", "#random"}, {"/1", ""}, {"/buffer 2", "#demo"},
		{"/buffer #random", "#random"}, {"/buffer demo", "#demo"}, {"/buffer ran", "#random"},
		{"/buffer status", ""}, {"/buffer bob", model.DMBuffer(FakeBobID)},
	} {
		enter(m, c.in)
		if got := m.current().name; got != c.want {
			t.Errorf("%s: at %q, want %q", c.in, got, c.want)
		}
	}
	enter(m, "/9")
	enter(m, "/buffer nope")
	txt := bufText(m, m.current())
	if !strings.Contains(txt, "no buffer 9") || !strings.Contains(txt, "no buffer nope") {
		t.Fatalf("errors:\n%s", txt)
	}
}

func TestNewBelow(t *testing.T) {
	m, fb := setupDemo(t, 100)
	send(m, alt('2'))
	b := m.current()
	l := m.layout()
	if l.below.ok {
		t.Fatal("badge at the bottom")
	}
	send(m, key(tea.KeyPgUp))
	if l = m.layout(); !l.below.ok || !strings.Contains(l.below.text, "lines below") {
		t.Fatalf("scrolled: %+v", l.below)
	}
	if strings.Contains(plainRows(m)[l.statusY], "below") {
		t.Fatal("status bar duplicates the badge")
	}
	for i := 0; i < 3; i++ {
		fb.Inject(model.Message{Buffer: "#demo", Author: FakeBobID, Nick: "bob", Text: "new"})
	}
	pump(m, fb)
	l = m.layout()
	rows := plainRows(m)
	if !strings.Contains(rows[l.below.y], "3 new below · End") || l.below.x+l.below.w != l.tlX+l.tlW {
		t.Fatalf("badge %+v row %q", l.below, rows[l.below.y])
	}
	// End: to the bottom (and the input cursor to the end)
	send(m, key(tea.KeyEnd))
	if b.scroll != 0 || m.layout().below.ok {
		t.Fatalf("end: scroll %d", b.scroll)
	}
	// scrolling up again starts a fresh count
	send(m, key(tea.KeyPgUp))
	if l = m.layout(); strings.Contains(l.below.text, "new") {
		t.Fatalf("stale count %q", l.below.text)
	}
	fb.Inject(model.Message{Buffer: "#demo", Author: FakeBobID, Nick: "bob", Text: "new"})
	pump(m, fb)
	send(m, key(tea.KeyCtrlEnd))
	if b.scroll != 0 {
		t.Fatal("ctrl+end")
	}
	// a click on the badge
	send(m, key(tea.KeyPgUp))
	l = m.layout()
	send(m, click(l.below.x+1, l.below.y))
	if b.scroll != 0 {
		t.Fatal("click")
	}
	// own messages do not count
	send(m, key(tea.KeyPgUp))
	fb.Inject(model.Message{Buffer: "#demo", Author: m.selfID, Nick: "me", Mine: true, Text: "mine"})
	pump(m, fb)
	if strings.Contains(m.layout().below.text, "new") {
		t.Fatal("own message counted")
	}
}
