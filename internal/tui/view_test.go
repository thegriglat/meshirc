package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/thegriglat/meshirc/internal/model"
)

func click(x, y int) tea.MouseMsg {
	return tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft}
}

func wheel(x, y int, up bool) tea.MouseMsg {
	b := tea.MouseButtonWheelDown
	if up {
		b = tea.MouseButtonWheelUp
	}
	return tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: b}
}

// plainRows is the View without ANSI codes, one string per row.
func plainRows(m *Model) []string {
	return strings.Split(stripANSI(m.View()), "\n")
}

// checkView asserts the View has exactly h rows of at most w cells.
func checkView(t *testing.T, m *Model, w, h int) {
	t.Helper()
	v := m.View()
	lines := strings.Split(v, "\n")
	if len(lines) != h {
		t.Errorf("%dx%d: %d rows", w, h, len(lines))
	}
	for i, l := range lines {
		if lw := lipgloss.Width(l); lw > w {
			t.Errorf("%dx%d: row %d width %d: %q", w, h, i, lw, stripANSI(l))
		}
	}
}

// manyChannels joins n extra channels so the sidebar overflows.
func manyChannels(t *testing.T, m *Model, fb *FakeBackend, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if err := fb.Join(context.Background(), fmt.Sprintf("#c%02d", i), ""); err != nil {
			t.Fatal(err)
		}
	}
	pump(m, fb)
}

const badLink = "meshirc://join/badboys?k=s3cretsecretsecretsecretsecret&p=" + FakeBobID

func injectInvite(fb *FakeBackend, from, nick, link string) {
	fb.Inject(model.Message{Buffer: model.DMBuffer(from), Author: from, Nick: nick, Kind: model.KindInvite, Text: link})
}

func TestViewSizes(t *testing.T) {
	m, fb := setupDemo(t, 40)
	manyChannels(t, m, fb, 25)
	injectInvite(fb, FakeBobID, "bob", badLink)
	fb.Inject(model.Message{Buffer: "#demo", Author: FakeAliceID, Nick: "a-very-long-nickname-indeed", Text: strings.Repeat("y", 250)})
	pump(m, fb)
	m.focusName("#demo")
	// a long member list (panel scrolled below) and an own message pending
	for i := 0; i < 40; i++ {
		fb.AddMessage(model.Message{Buffer: "#demo", Author: fmt.Sprintf("12D3KooWPeer%02d", i), Nick: strings.Repeat("n", i), Text: "x"})
	}
	run(m, m.membersCmd("#demo"))
	m.peers["#demo"] = 0
	enter(m, "pending "+strings.Repeat("z", 120))
	pump(m, fb)
	sizes := [][2]int{{1, 1}, {2, 1}, {1, 2}, {5, 2}, {10, 3}, {12, 4}, {39, 4}, {40, 5}, {41, 6},
		{60, 8}, {80, 24}, {89, 20}, {90, 20}, {91, 2}, {100, 30}, {120, 30}, {300, 80}, {20, 100}, {45, 3}}
	for _, sz := range sizes {
		send(m, tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		checkView(t, m, sz[0], sz[1])
		// scrolled, other buffers, sidebar scrolled
		send(m, key(tea.KeyPgUp))
		checkView(t, m, sz[0], sz[1])
		send(m, wheel(0, 1, false))
		send(m, wheel(sz[0]-2, 2, false))
		checkView(t, m, sz[0], sz[1])
		m.focus(len(m.buffers) - 1)
		checkView(t, m, sz[0], sz[1])
		m.focus(0)
		checkView(t, m, sz[0], sz[1])
		m.focusName("#demo")
	}
}

func TestClickSidebar(t *testing.T) {
	m, fb := setupDemo(t, 5)
	l := m.layout()
	if l.sideW == 0 || l.headerY != 0 || l.mainY != 1 {
		t.Fatalf("layout %+v", l)
	}
	send(m, click(2, l.mainY+1))
	if m.current().name != "#demo" {
		t.Fatalf("click row 1: current %q", m.current().name)
	}
	send(m, click(2, l.mainY+2))
	if m.current().name != "#random" {
		t.Fatalf("click row 2: current %q", m.current().name)
	}
	// below the last buffer, on the separator, in the timeline, on the
	// header: nothing changes
	for _, p := range [][2]int{{2, l.mainY + 3}, {l.sideW, l.mainY}, {l.tlX + 5, l.mainY}, {2, 0}, {2, l.statusY}} {
		send(m, click(p[0], p[1]))
		if m.current().name != "#random" {
			t.Fatalf("click %v switched to %q", p, m.current().name)
		}
	}
	_ = fb
}

// TestClickSidebarScrolled checks that every sidebar row hit-tests to the
// buffer drawn on it, with the list scrolled.
func TestClickSidebarScrolled(t *testing.T) {
	m, fb := setupDemo(t, 0)
	manyChannels(t, m, fb, 30)
	send(m, tea.WindowSizeMsg{Width: 100, Height: 15})
	m.focus(len(m.buffers) - 1) // forces the list to scroll
	l := m.layout()
	if l.sideOff == 0 {
		t.Fatalf("sidebar not scrolled: %+v", l)
	}
	check := func() {
		t.Helper()
		l := m.layout()
		rows := plainRows(m)
		for y := l.mainY; y < l.mainY+l.mainH; y++ {
			i := l.bufferAt(1, y)
			if i < 0 {
				t.Fatalf("row %d: no buffer", y)
			}
			if side := []rune(rows[y])[:l.sideW]; !strings.Contains(string(side), m.buffers[i].title) {
				t.Fatalf("row %d drawn %q, hit-tests to %q", y, string(side), m.buffers[i].title)
			}
		}
	}
	check()
	want := l.sideOff + 2
	send(m, click(3, l.mainY+2))
	if m.cur != want {
		t.Fatalf("clicked %d, current %d", want, m.cur)
	}
	// wheel over the sidebar scrolls the list, not the timeline
	before := m.layout().sideOff
	send(m, wheel(1, l.mainY+1, true))
	send(m, wheel(1, l.mainY+1, true))
	if got := m.layout().sideOff; got != before-2 {
		t.Fatalf("sideOff %d after 2 notches up from %d", got, before)
	}
	check()
	y := l.mainY + 4
	idx := m.layout().bufferAt(1, y)
	send(m, click(1, y))
	if m.cur != idx {
		t.Fatalf("after wheel: clicked %d, current %d", idx, m.cur)
	}
	// clicking keeps the list where it is (the clicked row is visible)
	if got := m.layout().sideOff; got != before-2 {
		t.Fatalf("click moved the list: %d", got)
	}
	for i := 0; i < 100; i++ {
		send(m, wheel(1, l.mainY, false))
	}
	if got := m.layout().sideOff; got != len(m.buffers)-l.sideH {
		t.Fatalf("wheel down to %d, want %d", got, len(m.buffers)-l.sideH)
	}
	check()
	for i := 0; i < 100; i++ {
		send(m, wheel(1, l.mainY, true))
	}
	if m.layout().sideOff != 0 || m.sideOff != 0 {
		t.Fatalf("wheel up to %d", m.layout().sideOff)
	}
	check()
	// keyboard focus brings the current buffer back into view
	m.focus(len(m.buffers) - 1)
	if l := m.layout(); m.cur < l.sideOff || m.cur >= l.sideOff+l.sideH {
		t.Fatalf("current %d not visible from %d", m.cur, l.sideOff)
	}
}

func TestWheelTimeline(t *testing.T) {
	m, fb := setupDemo(t, 300)
	send(m, alt('2'))
	b := m.current()
	l := m.layout()
	x, y := l.tlX+10, l.mainY+3
	send(m, wheel(x, y, true))
	if b.scroll != wheelLines {
		t.Fatalf("scroll %d after a notch up", b.scroll)
	}
	send(m, wheel(x, y, false))
	send(m, wheel(x, y, false))
	if b.scroll != 0 {
		t.Fatalf("scroll %d after notches down", b.scroll)
	}
	// wheel on the status bar or input also scrolls the timeline
	send(m, wheel(l.tlX, l.inputY, true))
	if b.scroll != wheelLines {
		t.Fatalf("scroll %d from input row", b.scroll)
	}
	// reaching the top asks for older history
	b.scroll = m.maxScroll(b)
	n := len(fb.Calls)
	_, cmd := m.Update(wheel(x, y, true))
	if cmd == nil || !b.loadingOlder {
		t.Fatalf("no history request at the top: calls %v", fb.Calls[n:])
	}
	run(m, cmd)
	if b.loadingOlder {
		t.Fatal("history not applied")
	}
}

func TestNewMessagesDivider(t *testing.T) {
	m, fb := setupDemo(t, 3)
	send(m, alt('2'))
	send(m, alt('1'))
	fb.Inject(model.Message{Buffer: "#demo", Author: FakeBobID, Nick: "bob", Text: "fresh"})
	pump(m, fb)
	send(m, alt('2'))
	txt := bufText(m, m.current())
	i, j := strings.Index(txt, "new messages"), strings.Index(txt, "fresh")
	if i < 0 || j < i || strings.Index(txt, "history line 2") > i {
		t.Fatalf("divider misplaced:\n%s", txt)
	}
	// leaving again moves the marker to the end
	send(m, alt('1'))
	send(m, alt('2'))
	if strings.Contains(bufText(m, m.current()), "new messages") {
		t.Fatal("stale divider")
	}
}

func TestInviteRenderAndAccept(t *testing.T) {
	m, fb := setupDemo(t, 0)
	injectInvite(fb, FakeBobID, "bob", badLink)
	pump(m, fb)
	// a notice in the current (status) buffer
	if st := bufText(m, m.status()); !strings.Contains(st, "bob·b0b0 invites you to #badboys - type /accept") {
		t.Fatalf("no global notice:\n%s", st)
	}
	dm := mustBuf(t, m, "@"+FakeBobID)
	txt := bufText(m, dm)
	if !strings.Contains(txt, "invites you to #badboys") || strings.Contains(txt, "s3cret") {
		t.Fatalf("invite render:\n%s", txt)
	}
	if n := len(m.bufferLines(dm)); n != 2 { // the verba volant header + the invite
		t.Fatalf("invite takes %d lines:\n%s", n-1, txt)
	}
	enter(m, "/accept")
	pump(m, fb)
	if last := fb.Calls[len(fb.Calls)-1]; !strings.HasPrefix(last, "Join #badboys s3cret") {
		t.Fatalf("calls %v", fb.Calls)
	}
	if m.current().name != "#badboys" {
		t.Fatalf("current %q", m.current().name)
	}
	if !strings.Contains(bufText(m, dm), "invited you to #badboys (accepted)") {
		t.Fatalf("not marked:\n%s", bufText(m, dm))
	}
	// no second acceptance
	n := len(fb.Calls)
	enter(m, "/accept")
	if len(fb.Calls) != n || !strings.Contains(bufText(m, m.current()), "no pending invites") {
		t.Fatalf("repeat accept: %v\n%s", fb.Calls[n:], bufText(m, m.current()))
	}
	enter(m, "/accept #badboys")
	if !strings.Contains(bufText(m, m.current()), "no pending invite to #badboys") {
		t.Fatalf("repeat accept by channel:\n%s", bufText(m, m.current()))
	}
}

func TestAcceptChoosesInvite(t *testing.T) {
	m, fb := setupDemo(t, 0)
	enter(m, "/accept")
	if !strings.Contains(bufText(m, m.status()), "no pending invites to accept") {
		t.Fatalf("no invites:\n%s", bufText(m, m.status()))
	}
	injectInvite(fb, FakeBobID, "bob", "meshirc://join/one?k=a")
	time.Sleep(2 * time.Millisecond)
	injectInvite(fb, FakeBobID, "bob", "meshirc://join/two?k=b")
	time.Sleep(2 * time.Millisecond)
	injectInvite(fb, FakeAliceID, "alice", "meshirc://join/three?k=c")
	pump(m, fb)

	// in bob's DM: the newest there (#two), not the newest overall
	m.focusName("@" + FakeBobID)
	enter(m, "/accept")
	pump(m, fb)
	if m.current().name != "#two" {
		t.Fatalf("accepted %q, want #two", m.current().name)
	}
	// by channel, anywhere
	enter(m, "/accept one")
	pump(m, fb)
	if m.current().name != "#one" {
		t.Fatalf("accepted %q, want #one", m.current().name)
	}
	// none in the current buffer: newest overall
	enter(m, "/accept")
	pump(m, fb)
	if m.current().name != "#three" {
		t.Fatalf("accepted %q, want #three", m.current().name)
	}
	// own outgoing invites are not acceptable
	fb.Inject(model.Message{Buffer: model.DMBuffer(FakeBobID), Author: FakeSelfID, Nick: "me", Kind: model.KindInvite,
		Text: "meshirc://join/mine?k=x", Mine: true})
	pump(m, fb)
	enter(m, "/accept")
	if !strings.Contains(bufText(m, m.current()), "no pending invites") {
		t.Fatalf("own invite accepted:\n%s", bufText(m, m.current()))
	}
	if !strings.Contains(bufText(m, mustBuf(t, m, "@"+FakeBobID)), "invite to #mine sent") {
		t.Fatalf("own invite render:\n%s", bufText(m, mustBuf(t, m, "@"+FakeBobID)))
	}
}

func TestClickInvite(t *testing.T) {
	m, fb := setupDemo(t, 0)
	injectInvite(fb, FakeBobID, "bob", badLink)
	pump(m, fb)
	m.focusName("@" + FakeBobID)
	l := m.layout()
	y := -1
	for i, r := range plainRows(m) {
		if strings.Contains(r, "invites you to #badboys") {
			y = i
		}
	}
	if y < 0 {
		t.Fatalf("invite not on screen:\n%s", stripANSI(m.View()))
	}
	send(m, click(l.tlX+30, y))
	pump(m, fb)
	if m.current().name != "#badboys" {
		t.Fatalf("click did not accept: current %q", m.current().name)
	}
	// clicking the accepted invite just switches to the channel
	m.focusName("@" + FakeBobID)
	n := len(fb.Calls)
	send(m, click(l.tlX+30, y))
	if m.current().name != "#badboys" || len(fb.Calls) != n {
		t.Fatalf("second click: current %q calls %v", m.current().name, fb.Calls[n:])
	}
}

// TestDemoSnapshot logs the plain 100x30 View of the demo (go test -v -run
// Snapshot) and checks the frame.
func TestDemoSnapshot(t *testing.T) {
	m, fb := setupDemo(t, 40)
	fb.Inject(model.Message{Buffer: "#demo", Author: FakeAliceID, Nick: "alice", Kind: model.KindAction, Text: "stretches"})
	fb.Inject(model.Message{Buffer: "#demo", Author: FakeBobID, Nick: "bob", Kind: model.KindFile,
		File: &model.FileRef{CID: "bafybeigdyrzt5sfp7udm7hu76uh7y26nf3efuylqabf3oclgtqy55fbzdi", Name: "slides.pdf", Size: 2345678}})
	fb.Inject(model.Message{Buffer: "#random", Author: FakeBobID, Nick: "bob", Text: "hey me, look"})
	injectInvite(fb, FakeBobID, "bob", badLink)
	pump(m, fb)
	send(m, alt('2'))
	send(m, alt('1'))
	fb.Inject(model.Message{Buffer: "#demo", Author: FakeBobID, Nick: "bob", Text: "welcome back"})
	pump(m, fb)
	send(m, alt('2'))
	rows := plainRows(m)
	t.Logf("\n%s", strings.Join(rows, "\n"))
	if len(rows) != 30 || !strings.Contains(rows[0], "meshirc") || !strings.Contains(rows[0], "#demo") {
		t.Fatalf("frame:\n%s", strings.Join(rows, "\n"))
	}
	if !strings.Contains(rows[28], "message #demo") {
		t.Fatalf("placeholder: %q", rows[28])
	}
}
