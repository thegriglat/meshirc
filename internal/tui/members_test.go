package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/thegriglat/meshirc/internal/model"
)

func header(m *Model) string { return stripANSI(m.headerBar(m.layout())) }

func TestHeaderSearchingThenOnline(t *testing.T) {
	m, fb := newTestModel(t)
	fb.SetOnline(FakeAliceID, false)
	enter(m, "/join #x")
	pump(m, fb)
	if m.current().name != "#x" || !strings.Contains(header(m), "searching for peers…") {
		t.Fatalf("header %q", header(m))
	}
	fb.SetOnline(FakeAliceID, true)
	pump(m, fb)
	if h := header(m); !strings.Contains(h, "1 online") || strings.Contains(h, "searching") || !strings.Contains(h, "2 known") {
		t.Fatalf("header %q", h)
	}
}

func TestHeaderDMPresenceAndNetwork(t *testing.T) {
	m, fb := newTestModel(t)
	b, _ := m.ensure(model.DMBuffer(FakeAliceID))
	m.focusName(b.name)
	if h := header(m); !strings.Contains(h, "online") || strings.Contains(h, "offline") {
		t.Fatalf("online header %q", h)
	}
	fb.SetOnline(FakeAliceID, false)
	pump(m, fb)
	if h := header(m); !strings.Contains(h, "offline") || !strings.Contains(h, "only while both are online") {
		t.Fatalf("offline header %q", h)
	}
	fb.SetOnline(FakeAliceID, true)
	pump(m, fb)
	if h := header(m); strings.Contains(h, "offline") {
		t.Fatalf("back online header %q", h)
	}

	// status buffer and status bar: meshirc peers and the DHT
	m.focus(0)
	fb.SetDHTReady(false)
	pump(m, fb)
	if h := header(m); !strings.Contains(h, "2 meshirc peers") || !strings.Contains(h, "dht: connecting") {
		t.Fatalf("status header %q", h)
	}
	fb.SetDHTReady(true)
	pump(m, fb)
	if h := header(m); !strings.Contains(h, "dht connected (42 connections)") {
		t.Fatalf("status header %q", h)
	}
	if s := stripANSI(m.statusBar(m.width)); !strings.Contains(s, "2 peers  dht 42") {
		t.Fatalf("status bar %q", s)
	}
}

func TestPendingMarkUntilPeers(t *testing.T) {
	m, fb := newTestModel(t)
	fb.SetOnline(FakeAliceID, false)
	enter(m, "/join #x")
	pump(m, fb)
	enter(m, "anyone here?")
	pump(m, fb)
	b := mustBuf(t, m, "#x")
	if !strings.Contains(bufText(m, b), "anyone here? (no peers yet, will sync)") {
		t.Fatalf("no pending mark:\n%s", bufText(m, b))
	}
	fb.SetOnline(FakeAliceID, true)
	pump(m, fb)
	if txt := bufText(m, b); strings.Contains(txt, "no peers yet") || !strings.Contains(txt, "anyone here?") {
		t.Fatalf("mark kept:\n%s", txt)
	}
	// sent with peers around: never marked
	enter(m, "hi alice")
	pump(m, fb)
	if strings.Contains(bufText(m, b), "no peers yet") {
		t.Fatal("marked with a peer online")
	}
	// a narrow pane: the note gets a line of its own, rows stay in width
	fb.SetOnline(FakeAliceID, false)
	pump(m, fb)
	enter(m, strings.Repeat("w", 40))
	pump(m, fb)
	send(m, tea.WindowSizeMsg{Width: 45, Height: 10})
	checkView(t, m, 45, 10)
	if !strings.Contains(bufText(m, b), "(no peers yet, will sync)") {
		t.Fatalf("narrow:\n%s", bufText(m, b))
	}
}

// panelRows returns the text of the member panel rows (after the separator).
func panelRows(m *Model) []string {
	l := m.layout()
	var out []string
	for _, r := range plainRows(m)[l.mainY : l.mainY+l.mainH] {
		rr := []rune(r)
		out = append(out, strings.TrimRight(string(rr[l.memX+1:]), " "))
	}
	return out
}

func TestMembersPanel(t *testing.T) {
	m, fb := setupDemo(t, 5)
	fb.AddMessage(model.Message{Buffer: "#demo", Author: "12D3KooWFakeCarolxxxxxxxxxxxxxxxxxxxxxxxxxxxxxca01", Nick: "carol", Text: "old"})
	fb.mu.Lock()
	fb.nicks["12D3KooWFakeCarolxxxxxxxxxxxxxxxxxxxxxxxxxxxxxca01"] = "carol"
	fb.mu.Unlock()
	send(m, tea.WindowSizeMsg{Width: 120, Height: 20})
	m.focusName("#demo")
	run(m, m.membersCmd("#demo"))
	l := m.layout()
	if l.memW < membersMinW || l.memW > membersMaxW || l.tlX+l.tlW != l.memX {
		t.Fatalf("layout %+v", l)
	}
	rows := panelRows(m)
	want := []string{" members (4)", " * alice·a11c", " * bob·b0b0", " * me·5e1f", "   carol·ca01"}
	for i, w := range want {
		if rows[i] != w {
			t.Fatalf("panel row %d = %q, want %q\n%s", i, rows[i], w, strings.Join(rows, "\n"))
		}
	}
	checkView(t, m, 120, 20)

	// away: "~" instead of "*", for peers and self; back restores it
	fb.SetPeerAway("#demo", FakeAliceID, "brb")
	enter(m, "/away lunch")
	pump(m, fb)
	if rows := panelRows(m); rows[1] != " ~ alice·a11c" || rows[3] != " ~ me·5e1f" {
		t.Fatalf("away rows:\n%s", strings.Join(rows, "\n"))
	}
	fb.SetPeerAway("#demo", FakeAliceID, "")
	enter(m, "/back")
	pump(m, fb)
	if rows := panelRows(m); rows[1] != " * alice·a11c" || rows[3] != " * me·5e1f" {
		t.Fatalf("back rows:\n%s", strings.Join(rows, "\n"))
	}

	// hidden: narrow terminal, other buffers, F2, /members
	send(m, tea.WindowSizeMsg{Width: membersMinTerm - 1, Height: 20})
	if m.layout().memW != 0 {
		t.Fatal("panel on a narrow terminal")
	}
	send(m, tea.WindowSizeMsg{Width: 120, Height: 20})
	m.focus(0)
	if m.layout().memW != 0 {
		t.Fatal("panel in the status buffer")
	}
	m.focusName("#demo")
	send(m, key(tea.KeyF2))
	if m.layout().memW != 0 || m.layout().tlW != 120-m.layout().tlX {
		t.Fatal("F2 did not hide")
	}
	send(m, key(tea.KeyF2))
	if m.layout().memW == 0 {
		t.Fatal("F2 did not show")
	}
	enter(m, "/members")
	if m.layout().memW != 0 {
		t.Fatal("/members did not hide")
	}
	enter(m, "/nicks")
	if m.layout().memW == 0 {
		t.Fatal("/nicks did not show")
	}

	// clicks: title and self do nothing, bob opens a DM
	l = m.layout()
	send(m, click(l.memX+3, l.mainY))
	send(m, click(l.memX+3, l.mainY+3))
	if m.current().name != "#demo" {
		t.Fatalf("click on title/self: %q", m.current().name)
	}
	send(m, click(l.memX+3, l.mainY+2))
	if m.current().name != "@"+FakeBobID {
		t.Fatalf("click on bob: %q", m.current().name)
	}
	if m.layout().memW != 0 {
		t.Fatal("panel in a DM")
	}
}

func TestMembersPanelScroll(t *testing.T) {
	m, fb := setupDemo(t, 0)
	for i := 0; i < 30; i++ {
		id := fmt.Sprintf("12D3KooWFakePeer%02dxxxxxxxxxxxxxxxxxxxxxxxxxxxxx%04d", i, i)
		fb.AddMessage(model.Message{Buffer: "#demo", Author: id, Nick: fmt.Sprintf("p%02d", i), Text: "x"})
	}
	send(m, tea.WindowSizeMsg{Width: 100, Height: 12})
	m.focusName("#demo")
	run(m, m.membersCmd("#demo"))
	l := m.layout()
	first := panelRows(m)[1]
	send(m, wheel(l.memX+2, l.mainY+2, false))
	if got := panelRows(m)[1]; got == first || m.memberOff(l) != 1 {
		t.Fatalf("wheel down: %q off %d", got, m.memberOff(l))
	}
	// the timeline did not scroll
	if m.current().scroll != 0 {
		t.Fatal("timeline scrolled")
	}
	for i := 0; i < 50; i++ {
		send(m, wheel(l.memX+2, l.mainY+2, false))
	}
	n := len(m.mem.lists["#demo"])
	if off := m.memberOff(l); off != n-(l.mainH-1) {
		t.Fatalf("clamped off %d, n %d", off, n)
	}
	// every visible member row hit-tests to the member drawn there
	rows := panelRows(m)
	for r := 1; r < l.mainH; r++ {
		mb, ok := m.memberAt(l, l.memX+2, l.mainY+r)
		if !ok || !strings.Contains(rows[r], memberName(mb)) {
			t.Fatalf("row %d %q -> %+v %v", r, rows[r], mb, ok)
		}
	}
	for i := 0; i < 50; i++ {
		send(m, wheel(l.memX+2, l.mainY+2, true))
	}
	if m.memberOff(l) != 0 || panelRows(m)[1] != first {
		t.Fatal("wheel up")
	}
	checkView(t, m, 100, 12)
}
