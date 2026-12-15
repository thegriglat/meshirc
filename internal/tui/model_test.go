package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/thegriglat/meshirc/internal/chat"
	"github.com/thegriglat/meshirc/internal/model"
)

// --- harness ---

func newTestModel(t *testing.T) (*Model, *FakeBackend) {
	t.Helper()
	fb := NewFakeBackend("me")
	fb.DownloadDir = t.TempDir()
	fb.XferStep = 5 * time.Millisecond
	t.Cleanup(func() { _ = fb.Close() })
	m := newModel(fb, false)
	send(m, tea.WindowSizeMsg{Width: 100, Height: 30})
	return m, fb
}

// send feeds msg to Update and runs the resulting commands.
func send(m *Model, msg tea.Msg) {
	_, cmd := m.Update(msg)
	run(m, cmd)
}

// run executes cmd and feeds its result back; commands that do not return
// promptly (cursor blink ticks) are abandoned.
func run(m *Model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	ch := make(chan tea.Msg, 1)
	go func() { ch <- cmd() }()
	var msg tea.Msg
	select {
	case msg = <-ch:
	case <-time.After(100 * time.Millisecond):
		return
	}
	switch msg := msg.(type) {
	case nil:
	case tea.BatchMsg:
		for _, c := range msg {
			run(m, c)
		}
	case tea.QuitMsg:
	default:
		if isCursorMsg(msg) {
			return
		}
		send(m, msg)
	}
}

func isCursorMsg(msg tea.Msg) bool {
	return strings.Contains(strings.ToLower(fmt.Sprintf("%T", msg)), "blink")
}

// pump drains pending backend events into the model.
func pump(m *Model, fb *FakeBackend) {
	for {
		select {
		case ev := <-fb.Events():
			send(m, eventMsg{ev})
		default:
			return
		}
	}
}

func key(t tea.KeyType) tea.KeyMsg { return tea.KeyMsg{Type: t} }

func alt(r rune) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}, Alt: true} }

func typeText(m *Model, s string) {
	send(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)})
}

func enter(m *Model, line string) {
	typeText(m, line)
	send(m, key(tea.KeyEnter))
}

func names(m *Model) []string {
	var out []string
	for _, b := range m.buffers {
		out = append(out, b.title)
	}
	return out
}

func bufText(m *Model, b *buffer) string {
	var sb strings.Builder
	for _, l := range m.bufferLines(b) {
		sb.WriteString(stripANSI(l))
		sb.WriteByte('\n')
	}
	return sb.String()
}

func mustBuf(t *testing.T, m *Model, name string) *buffer {
	t.Helper()
	_, b := m.find(name)
	if b == nil {
		t.Fatalf("no buffer %q; have %v", name, names(m))
	}
	return b
}

func setupDemo(t *testing.T, n int) (*Model, *FakeBackend) {
	m, fb := newTestModel(t)
	fb.SetupDemo(n)
	pump(m, fb)
	return m, fb
}

// --- tests ---

func TestInitLoadsChannels(t *testing.T) {
	fb := NewFakeBackend("me")
	defer fb.Close()
	fb.SetupDemo(5)
	for len(fb.Events()) > 0 { // events not consumed: Init must still find channels
		<-fb.Events()
	}
	m := newModel(fb, true)
	if m.Init() == nil {
		t.Fatal("Init returned nil")
	}
	m.listen = false
	run(m, m.loadChannelsCmd())
	if got := names(m); strings.Join(got, ",") != "status,#demo,#random" {
		t.Fatalf("buffers = %v", got)
	}
	if n := len(mustBuf(t, m, "#demo").items); n != 5 {
		t.Fatalf("#demo history items = %d, want 5", n)
	}
	if v := m.View(); !strings.Contains(v, "#demo") {
		t.Fatalf("view lacks sidebar:\n%s", v)
	}
}

func TestSwitchBuffers(t *testing.T) {
	m, _ := setupDemo(t, 3)
	if got := strings.Join(names(m), ","); got != "status,#demo,#random" {
		t.Fatalf("buffers = %v", got)
	}
	if m.cur != 0 {
		t.Fatalf("startup focus moved to %d", m.cur)
	}
	send(m, key(tea.KeyCtrlN))
	if m.current().name != "#demo" {
		t.Fatalf("ctrl+n -> %q", m.current().name)
	}
	send(m, key(tea.KeyCtrlP))
	send(m, key(tea.KeyCtrlP))
	if m.current().name != "#random" {
		t.Fatalf("ctrl+p wrap -> %q", m.current().name)
	}
	send(m, alt('2'))
	if m.current().name != "#demo" {
		t.Fatalf("alt+2 -> %q", m.current().name)
	}
	send(m, alt('9'))
	if m.current().name != "#demo" {
		t.Fatalf("alt+9 out of range moved to %q", m.current().name)
	}
	if m.input.Value() != "" {
		t.Fatalf("alt keys leaked into input: %q", m.input.Value())
	}
}

func TestUnreadAndHighlight(t *testing.T) {
	m, fb := setupDemo(t, 0)
	demo := mustBuf(t, m, "#demo")
	fb.Inject(model.Message{Buffer: "#demo", Author: FakeAliceID, Nick: "alice", Text: "hi all"})
	fb.Inject(model.Message{Buffer: "#demo", Author: FakeBobID, Nick: "bob", Text: "yo"})
	pump(m, fb)
	if demo.unread != 2 || demo.highlight {
		t.Fatalf("unread=%d highlight=%v, want 2,false", demo.unread, demo.highlight)
	}
	fb.Inject(model.Message{Buffer: "#demo", Author: FakeBobID, Nick: "bob", Text: "hey Me, look"})
	pump(m, fb)
	if !demo.highlight || demo.unread != 3 {
		t.Fatalf("mention: unread=%d highlight=%v", demo.unread, demo.highlight)
	}
	if side := stripANSI(strings.Join(m.sidebarRows(m.layout()), "\n")); !strings.Contains(side, "#demo") ||
		!strings.Contains(side, " 3! ") {
		t.Fatalf("sidebar lacks marker:\n%s", side)
	}
	// "meh" is not a mention of "me"
	fb.Inject(model.Message{Buffer: "#random", Author: FakeBobID, Nick: "bob", Text: "meh, memes"})
	pump(m, fb)
	if mustBuf(t, m, "#random").highlight {
		t.Fatal("partial word counted as mention")
	}
	m.focusName("#demo")
	if demo.unread != 0 || demo.highlight {
		t.Fatal("focus did not clear markers")
	}
	// own messages never count as unread
	m.focusName("")
	_ = fb.Send(context.Background(), "#demo", "text", "mine")
	pump(m, fb)
	if demo.unread != 0 {
		t.Fatalf("own message unread=%d", demo.unread)
	}
}

func TestSendMessage(t *testing.T) {
	m, fb := setupDemo(t, 0)
	enter(m, "hello?")
	if len(fb.Calls) != 2 || !strings.Contains(bufText(m, m.status()), "join a channel first") {
		t.Fatalf("send in status: calls=%v\n%s", fb.Calls, bufText(m, m.status()))
	}
	send(m, alt('2'))
	enter(m, "hi all")
	if m.input.Value() != "" {
		t.Fatalf("input not cleared: %q", m.input.Value())
	}
	if last := fb.Calls[len(fb.Calls)-1]; last != "Send #demo text hi all" {
		t.Fatalf("last call %q", last)
	}
	pump(m, fb)
	txt := bufText(m, m.current())
	if !strings.Contains(txt, "me·5e1f │ hi all") {
		t.Fatalf("echo missing:\n%s", txt)
	}
	enter(m, "/me waves")
	pump(m, fb)
	if !strings.Contains(bufText(m, m.current()), "* │ me·5e1f waves") {
		t.Fatalf("action missing:\n%s", bufText(m, m.current()))
	}
	enter(m, "/nope")
	if !strings.Contains(bufText(m, m.current()), "unknown command /nope") {
		t.Fatal("unknown command not reported")
	}
}

func TestDMBufferAutoCreate(t *testing.T) {
	m, fb := setupDemo(t, 0)
	fb.Inject(model.Message{Buffer: model.DMBuffer(FakeAliceID), Author: FakeAliceID, Nick: "alice", Text: "psst"})
	pump(m, fb)
	b := mustBuf(t, m, "@"+FakeAliceID)
	if b.title != "@alice·a11c" || !b.highlight || b.unread != 1 {
		t.Fatalf("dm buffer: title=%q hl=%v unread=%d", b.title, b.highlight, b.unread)
	}
	if m.current() == b {
		t.Fatal("incoming DM stole focus")
	}
	// /msg switches to the returned buffer
	enter(m, "/msg bob hello bob")
	pump(m, fb)
	if m.current().name != "@"+FakeBobID {
		t.Fatalf("focus %q after /msg", m.current().name)
	}
	if !strings.Contains(bufText(m, m.current()), "hello bob") {
		t.Fatalf("dm text missing:\n%s", bufText(m, m.current()))
	}
	// channels stay before DMs in the sidebar
	enter(m, "/join zzz")
	pump(m, fb)
	got := strings.Join(names(m), ",")
	if got != "status,#demo,#random,#zzz,@alice·a11c,@bob·b0b0" {
		t.Fatalf("order %s", got)
	}
	if m.current().name != "#zzz" {
		t.Fatalf("join did not focus: %q", m.current().name)
	}
	enter(m, "/msg nobody hi")
	if !strings.Contains(bufText(m, m.current()), "unknown peer") {
		t.Fatal("/msg error not shown")
	}
}

func TestHistoryPrependDedupe(t *testing.T) {
	m, fb := setupDemo(t, 450)
	send(m, alt('2'))
	b := m.current()
	countMsgs := func() int {
		n := 0
		for _, it := range b.items {
			if it.kind == itemMsg {
				n++
			}
		}
		return n
	}
	if countMsgs() != historyPage {
		t.Fatalf("initial history %d", countMsgs())
	}
	// re-delivering an already loaded message must not duplicate it
	hist, _ := fb.History("#demo", 1, model.Cursor{})
	send(m, eventMsg{chat.Event{Type: chat.EvMessage, Msg: &hist[0]}})
	if countMsgs() != historyPage {
		t.Fatal("duplicate live message added")
	}
	for i := 0; i < 200 && !b.noMoreHistory; i++ {
		send(m, key(tea.KeyPgUp))
	}
	if !b.noMoreHistory {
		t.Fatal("never reached beginning of history")
	}
	if countMsgs() != 450 {
		t.Fatalf("after scrollback: %d messages, want 450", countMsgs())
	}
	seen := map[string]bool{}
	var prev model.Cursor
	for _, it := range b.items {
		if it.kind != itemMsg {
			continue
		}
		if seen[it.msg.ID] {
			t.Fatalf("duplicate %s", it.msg.ID)
		}
		seen[it.msg.ID] = true
		if it.msg.Cursor().Compare(prev) < 0 {
			t.Fatal("items out of order")
		}
		prev = it.msg.Cursor()
	}
	if b.scroll == 0 {
		t.Fatal("expected to be scrolled up")
	}
	if !strings.Contains(m.View(), "history line 0:") {
		t.Fatalf("top of history not visible:\n%s", m.View())
	}
	// PgDn back to the bottom
	for i := 0; i < 500 && b.scroll > 0; i++ {
		send(m, key(tea.KeyPgDown))
	}
	if b.scroll != 0 || !strings.Contains(m.View(), "history line 449:") {
		t.Fatalf("not at bottom: scroll=%d", b.scroll)
	}
}

func TestTabCompletion(t *testing.T) {
	m, fb := setupDemo(t, 0)
	send(m, alt('2'))
	fb.Inject(model.Message{Buffer: "#demo", Author: "12D3KooWcarolxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxcafe", Nick: "carol", Text: "hi"})
	pump(m, fb)

	typeText(m, "al")
	send(m, key(tea.KeyTab))
	if v := m.input.Value(); v != "alice: " {
		t.Fatalf("BOL completion %q", v)
	}
	send(m, key(tea.KeyEnter))
	pump(m, fb)

	typeText(m, "thanks b")
	send(m, key(tea.KeyTab))
	if v := m.input.Value(); v != "thanks bob " {
		t.Fatalf("mid-line completion %q", v)
	}
	m.input.SetValue("")

	// cycling from an empty prefix: alice, bob, carol (seen author), not me
	send(m, key(tea.KeyTab))
	var got []string
	for i := 0; i < 4; i++ {
		got = append(got, m.input.Value())
		send(m, key(tea.KeyTab))
	}
	if strings.Join(got, "|") != "alice: |bob: |carol: |alice: " {
		t.Fatalf("cycle %q", got)
	}
	m.input.SetValue("")
	typeText(m, "zz")
	send(m, key(tea.KeyTab))
	if m.input.Value() != "zz" {
		t.Fatalf("no-match changed input: %q", m.input.Value())
	}
}

func TestInputHistory(t *testing.T) {
	m, _ := setupDemo(t, 0)
	send(m, alt('2'))
	enter(m, "one")
	enter(m, "two")
	typeText(m, "dra")
	send(m, key(tea.KeyUp))
	if m.input.Value() != "two" {
		t.Fatalf("up1 %q", m.input.Value())
	}
	send(m, key(tea.KeyUp))
	send(m, key(tea.KeyUp))
	if m.input.Value() != "one" {
		t.Fatalf("up2 %q", m.input.Value())
	}
	send(m, key(tea.KeyDown))
	send(m, key(tea.KeyDown))
	if m.input.Value() != "dra" {
		t.Fatalf("draft %q", m.input.Value())
	}
}

func TestResizeTiny(t *testing.T) {
	m, fb := setupDemo(t, 30)
	send(m, alt('2'))
	fb.Inject(model.Message{Buffer: "#demo", Author: FakeAliceID, Nick: "alice", Text: strings.Repeat("x", 300)})
	pump(m, fb)
	for _, sz := range [][2]int{{0, 0}, {10, 3}, {1, 1}, {3, 10}, {200, 2}, {39, 5}, {41, 6}, {-5, -5}, {100, 30}} {
		send(m, tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		send(m, key(tea.KeyPgUp))
		v := m.View()
		if sz[0] <= 0 || sz[1] <= 0 {
			if v != "" {
				t.Fatalf("%v: non-empty view", sz)
			}
			continue
		}
		lines := strings.Split(v, "\n")
		if len(lines) != sz[1] {
			t.Errorf("%v: %d lines", sz, len(lines))
		}
		for _, l := range lines {
			if w := lipgloss.Width(l); w > sz[0] {
				t.Errorf("%v: line width %d: %q", sz, w, l)
			}
		}
	}
}

func TestQuit(t *testing.T) {
	m, fb := newTestModel(t)
	_, cmd := m.Update(key(tea.KeyCtrlC))
	if cmd == nil {
		t.Fatal("no quit cmd")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok || !fb.IsClosed() {
		t.Fatal("ctrl+c did not close backend and quit")
	}
	m2, fb2 := newTestModel(t)
	typeText(m2, "/quit")
	_, cmd = m2.Update(key(tea.KeyEnter))
	if _, ok := cmd().(tea.QuitMsg); !ok || !fb2.IsClosed() {
		t.Fatal("/quit did not close backend and quit")
	}
}

func TestCommandsAgainstFake(t *testing.T) {
	m, fb := setupDemo(t, 0)
	m.mem.hidden = true // full-width timeline: long paths are matched unwrapped
	enter(m, "/create secretroom")
	pump(m, fb)
	if m.current().name != "#secretroom" || !strings.Contains(bufText(m, m.current()), "invite link:") || !strings.Contains(bufText(m, m.current()), "meshirc://join/secretroom?k=") {
		t.Fatalf("/create: %q\n%s", m.current().name, bufText(m, m.current()))
	}
	enter(m, "/link")
	if !strings.Contains(bufText(m, m.current()), "invite link for #secretroom") {
		t.Fatal("/link")
	}
	enter(m, "/who")
	if !strings.Contains(bufText(m, m.current()), "me·5e1f alice·a11c") {
		t.Fatalf("/who:\n%s", bufText(m, m.current()))
	}
	enter(m, "/invite bob")
	pump(m, fb)
	if !strings.Contains(bufText(m, m.current()), "invited bob to #secretroom") {
		t.Fatal("/invite")
	}
	enter(m, "/leave")
	pump(m, fb)
	if _, b := m.find("#secretroom"); b != nil {
		t.Fatal("/leave kept buffer")
	}
	enter(m, "/join meshirc://join/linked?k=zz")
	pump(m, fb)
	if m.current().name != "#linked" {
		t.Fatalf("join link focus %q", m.current().name)
	}
	enter(m, "/nick neo")
	pump(m, fb)
	if m.nick != "neo" || !strings.Contains(m.statusBar(m.width), "neo·5e1f") {
		t.Fatalf("nick %q", m.nick)
	}
	enter(m, "/share /definitely/not/here")
	if !strings.Contains(flatText(bufText(m, m.current())), "no such file") {
		t.Fatalf("/share error:\n%s", bufText(m, m.current()))
	}
	p := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(p, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	enter(m, "/share "+p)
	pump(m, fb)
	txt := fileLine(m.current().files[0])
	if txt != "[1] notes.txt  5 B  shared from "+p+" - click or /open 1" {
		t.Fatalf("file line:\n%s", txt)
	}
	cid := m.current().files[0].ref.CID
	enter(m, "/get "+cid[:16])
	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(flatText(bufText(m, m.current())), "saved "+filepath.Join(fb.DownloadDir, "notes.txt")) {
		if time.Now().After(deadline) {
			t.Fatalf("no transfer completion:\n%s", bufText(m, m.current()))
		}
		time.Sleep(20 * time.Millisecond)
		pump(m, fb)
	}
	enter(m, "/peers")
	if !strings.Contains(bufText(m, m.current()), "meshirc peers: 2") {
		t.Fatal("/peers")
	}
	enter(m, "/help")
	if !strings.Contains(bufText(m, m.current()), "/join #chan [secret]") {
		t.Fatal("/help")
	}
	enter(m, "/clear")
	if len(m.current().items) != 0 {
		t.Fatal("/clear")
	}
}

func TestEventsRouting(t *testing.T) {
	m, _ := setupDemo(t, 0)
	send(m, eventMsg{chat.Event{Type: chat.EvError, Buffer: "#demo", Text: "boom"}})
	send(m, eventMsg{chat.Event{Type: chat.EvNotice, Buffer: "#unknown", Text: "lost"}})
	send(m, eventMsg{chat.Event{Type: chat.EvTransfer, Buffer: "", Text: "xfer 10%"}})
	send(m, eventMsg{chat.Event{Type: chat.EvPeers, Buffer: "#demo", Count: 7}})
	send(m, eventMsg{chat.Event{Type: chat.EvDMOpened, Buffer: "@" + FakeBobID, Text: "bob"}})
	send(m, eventMsg{chat.Event{Type: chat.EvMessage, Msg: nil}})
	if !strings.Contains(bufText(m, mustBuf(t, m, "#demo")), "!! │ boom") {
		t.Fatal("error not in #demo")
	}
	st := bufText(m, m.status())
	if !strings.Contains(st, "[#unknown] lost") || !strings.Contains(st, "xfer 10%") {
		t.Fatalf("status:\n%s", st)
	}
	if m.peers["#demo"] != 7 {
		t.Fatal("peers")
	}
	mustBuf(t, m, "@"+FakeBobID)
	m.focusName("#demo")
	if !strings.Contains(m.headerBar(m.layout()), "7 online") {
		t.Fatalf("header %q", m.headerBar(m.layout()))
	}
	send(m, eventMsg{chat.Event{Type: chat.EvParted, Buffer: "#demo"}})
	if _, b := m.find("#demo"); b != nil || m.cur < 0 || m.cur >= len(m.buffers) {
		t.Fatalf("part: cur=%d buffers=%v", m.cur, names(m))
	}
}

func TestSanitizeAndRender(t *testing.T) {
	m, fb := setupDemo(t, 0)
	send(m, alt('2'))
	fb.Inject(model.Message{Buffer: "#demo", Author: FakeAliceID, Nick: "ali\x1b[31mce", Text: "evil\x1b]0;pwned\x07\nnext"})
	pump(m, fb)
	for _, l := range m.bufferLines(m.current()) {
		if strings.Contains(l, "\x07") || strings.Contains(l, "\x1b]") || strings.Contains(l, "\n") {
			t.Fatalf("control chars leaked: %q", l)
		}
	}
	if !strings.Contains(bufText(m, m.current()), "evil]0;pwned next") {
		t.Fatalf("sanitized text:\n%s", bufText(m, m.current()))
	}
}

// longLinkBackend returns a long addressed link from Invite.
type longLinkBackend struct {
	*FakeBackend
	link   string
	target string
}

func (b *longLinkBackend) Invite(ctx context.Context, target, channel string) (string, error) {
	b.target = target
	return b.link, nil
}

// linkRows finds link in the rendered lines of buf: it must start a row at
// column 0 and continue, uninterrupted, at column 0 of the following rows.
func linkRows(t *testing.T, m *Model, buf *buffer, link string) {
	t.Helper()
	lines := m.bufferLines(buf)
	for i, l := range lines {
		l = strings.TrimRight(stripANSI(l), " ")
		if !strings.HasPrefix(link, l) || len(l) < 8 {
			continue
		}
		got := l
		for j := i + 1; j < len(lines) && len(got) < len(link); j++ {
			got += strings.TrimRight(stripANSI(lines[j]), " ")
		}
		if got == link {
			return
		}
	}
	t.Fatalf("link %q not rendered contiguously:\n%s", link, bufText(m, buf))
}

func TestInviteAddressedLinkShownInFull(t *testing.T) {
	fb := NewFakeBackend("me")
	t.Cleanup(func() { _ = fb.Close() })
	link := "meshirc://join/demo?k=" + strings.Repeat("Ab3", 40) + "&e=" + strings.Repeat("Zx9-", 30) + "&p=12D3KooWEnd"
	lb := &longLinkBackend{FakeBackend: fb, link: link}
	m := newModel(lb, false)
	send(m, tea.WindowSizeMsg{Width: 70, Height: 30})
	fb.SetupDemo(0)
	pump(m, fb)
	send(m, alt('2'))
	if m.current().name != "#demo" {
		t.Fatalf("current %q", m.current().name)
	}
	card := "meshirc://id/12D3KooWAbCdEf?age=age1QL3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p"
	enter(m, "/invite "+card)
	pump(m, fb)
	if lb.target != card {
		t.Fatalf("target mangled: %q", lb.target)
	}
	txt := bufText(m, m.current())
	if !strings.Contains(flatText(txt), "only they can open it") {
		t.Fatalf("no explanation:\n%s", txt)
	}
	linkRows(t, m, m.current(), link)
	// Still whole when the pane is resized.
	send(m, tea.WindowSizeMsg{Width: 45, Height: 30})
	linkRows(t, m, m.current(), link)
}

func TestIDCommand(t *testing.T) {
	m, fb := setupDemo(t, 0)
	enter(m, "/id")
	pump(m, fb)
	txt := bufText(m, m.current())
	if !strings.Contains(txt, "share this so others can") || !strings.Contains(txt, "/invite you") {
		t.Fatalf("no explanation:\n%s", txt)
	}
	linkRows(t, m, m.current(), fb.IDCard())
	enter(m, "/id x")
	if !strings.Contains(bufText(m, m.current()), "usage: /id") {
		t.Fatalf("/id x:\n%s", bufText(m, m.current()))
	}
	enter(m, "/help")
	if !strings.Contains(bufText(m, m.current()), "/id ") {
		t.Fatal("help lacks /id")
	}
}

// flatText joins wrapped timeline text: drops the nick column separator and
// collapses whitespace, so phrases split by soft wrapping still match.
func flatText(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "│", "")), " ")
}

// TestDMHeader: a DM buffer starts with one local "verba volant" line that
// stays on top, even above older messages.
func TestDMHeader(t *testing.T) {
	m, _ := setupDemo(t, 0)
	buf := "@" + FakeBobID
	send(m, eventMsg{chat.Event{Type: chat.EvDMOpened, Buffer: buf, Text: "bob"}})
	send(m, eventMsg{chat.Event{Type: chat.EvMessage, Msg: &model.Message{
		ID: "d1", Buffer: buf, Author: FakeBobID, Nick: "bob", Kind: model.KindText,
		Text: "earlier", TS: time.Now().Add(-time.Hour)}}})
	send(m, eventMsg{chat.Event{Type: chat.EvDMOpened, Buffer: buf, Text: "bob"}})
	b := mustBuf(t, m, buf)
	if len(b.items) == 0 || b.items[0].text != verbaVolant {
		t.Fatalf("first line not the header:\n%s", bufText(m, b))
	}
	if n := strings.Count(bufText(m, b), verbaVolant); n != 1 {
		t.Fatalf("header shown %d times", n)
	}
	if strings.Contains(bufText(m, mustBuf(t, m, "#demo")), verbaVolant) {
		t.Fatal("header in a channel")
	}
}
