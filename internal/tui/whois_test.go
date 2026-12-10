package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/thegriglat/meshirc/internal/chat"
	"github.com/thegriglat/meshirc/internal/model"
)

// lineTexts is the text of the notice/error lines of b, unwrapped.
func lineTexts(b *buffer) string {
	var sb strings.Builder
	for _, it := range b.items {
		if it.kind != itemMsg {
			sb.WriteString(it.text + "\n")
		}
	}
	return sb.String()
}

func TestParsePeerCommands(t *testing.T) {
	for line, want := range map[string]Command{
		"/whois alice":        {Kind: CmdWhois, Target: "alice"},
		"/wi alice·a11c":      {Kind: CmdWhois, Target: "alice·a11c"},
		"/ignore":             {Kind: CmdIgnore},
		"/ignore bob":         {Kind: CmdIgnore, Target: "bob"},
		"/unignore bob":       {Kind: CmdUnignore, Target: "bob"},
		"/notify":             {Kind: CmdNotify},
		"/notify none":        {Kind: CmdNotify, Text: "none"},
		"/notify MENTIONS":    {Kind: CmdNotify, Text: "mentions"},
		"/notify #x":          {Kind: CmdNotify, Target: "#x"},
		"/notify 3 all":       {Kind: CmdNotify, Target: "3", Text: "all"},
		"/notify @bob none":   {Kind: CmdNotify, Target: "@bob", Text: "none"},
		"/notify #x mentions": {Kind: CmdNotify, Target: "#x", Text: "mentions"},
	} {
		got, err := ParseCommand(line)
		if err != nil || got.Kind != want.Kind || got.Target != want.Target || got.Text != want.Text {
			t.Errorf("%q: %+v %v", line, got, err)
		}
	}
	for _, bad := range []string{"/whois", "/whois a b", "/ignore a b", "/unignore", "/notify #x loud", "/notify a b c"} {
		if _, err := ParseCommand(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	// every described command parses and is in /help
	help := strings.Join(helpLines, "\n")
	for _, name := range []string{"whois", "ignore", "unignore", "notify"} {
		if _, err := ParseCommand("/" + name + " x"); err != nil && !strings.Contains(err.Error(), "usage") {
			t.Errorf("/%s: %v", name, err)
		}
		if !strings.Contains(help, "/"+name) {
			t.Errorf("/%s not in help", name)
		}
	}
}

func TestWhoisOutput(t *testing.T) {
	m, fb := setupDemo(t, 3)
	m.focusName("#demo")
	enter(m, "/whois alice")
	pump(m, fb)
	txt := lineTexts(m.current())
	for _, want := range []string{"alice·a11c", "peer id:\n" + FakeAliceID, "fingerprint", "age key:\nage1fakealice",
		"connection   direct", "last seen", "channels     #demo #random"} {
		if !strings.Contains(txt, want) {
			t.Errorf("no %q in:\n%s", want, txt)
		}
	}
	enter(m, "/whois bob")
	if txt := bufText(m, m.current()); !strings.Contains(txt, "relay (limited)") || !strings.Contains(txt, "was          bobby") {
		t.Errorf("whois bob:\n%s", txt)
	}
	enter(m, "/whois me")
	if txt := bufText(m, m.current()); !strings.Contains(txt, "me·5e1f (you)") {
		t.Errorf("whois self:\n%s", txt)
	}
	enter(m, "/whois nobody")
	if txt := bufText(m, m.current()); !strings.Contains(txt, `unknown peer "nobody"`) {
		t.Errorf("whois unknown:\n%s", txt)
	}
}

func TestWhoisLines(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	w := chat.WhoisInfo{PeerID: "12D3KooWxyz9f2c", Nick: "alice", Fingerprint: "aaaa bbbb cccc dddd eeee",
		Conn: "not connected", PastNicks: []string{"al", "ally"}, Ignored: true}
	var rows []string
	for _, r := range whoisLines(w, now) {
		rows = append(rows, r.String())
	}
	got := strings.Join(rows, "\n")
	for _, want := range []string{"alice·9f2c", "last seen    never", "channels     none", "was          al, ally", "ignored      yes"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "age key") {
		t.Error("age key shown without one")
	}
	for d, want := range map[time.Duration]string{10 * time.Second: "just now", 5 * time.Minute: "5m ago",
		3 * time.Hour: "3h ago", 72 * time.Hour: "3d ago"} {
		if got := ago(d); got != want {
			t.Errorf("ago(%v) = %q", d, got)
		}
	}
}

func TestSpoofWarningAndAmbiguousWhois(t *testing.T) {
	m, fb := setupDemo(t, 0)
	m.focusName("#random")
	fb.SpoofAlice("#demo")
	pump(m, fb)
	demo := mustBuf(t, m, "#demo")
	txt := lineTexts(demo)
	want := "warning: nick alice is now used by a different key (alice·9f2c, before: alice·a11c) — /whois to check"
	if !strings.Contains(txt, want) {
		t.Fatalf("no warning in:\n%s", txt)
	}
	var warn *item
	for _, it := range demo.items {
		if it.kind == itemNotice && strings.HasPrefix(it.text, "warning:") {
			warn = it
		}
	}
	if warn == nil || !warn.highlight {
		t.Fatal("warning does not stand out")
	}
	enter(m, "/whois alice")
	pump(m, fb)
	txt = bufText(m, m.current())
	if !strings.Contains(flatText(txt), "nick alice is used by 2 keys: alice·9f2c, alice·a11c") {
		t.Fatalf("ambiguous whois:\n%s", txt)
	}
	enter(m, "/whois alice·9f2c")
	pump(m, fb)
	if txt = bufText(m, m.current()); !strings.Contains(txt, "connection   not connected") {
		t.Fatalf("whois alice·9f2c:\n%s", txt)
	}
}

func TestIgnoreUnignore(t *testing.T) {
	m, fb := setupDemo(t, 6) // history: alice and bob
	m.focusName("#random")
	demo := mustBuf(t, m, "#demo")
	if !strings.Contains(bufText(m, demo), "bob·b0b0") {
		t.Fatal("no bob in history")
	}
	enter(m, "/ignore")
	if !strings.Contains(bufText(m, m.current()), "nobody is ignored") {
		t.Fatal("empty list")
	}
	enter(m, "/ignore bob")
	pump(m, fb)
	if txt := bufText(m, m.current()); !strings.Contains(txt, "ignoring bob·b0b0") {
		t.Fatalf("ignore:\n%s", txt)
	}
	if strings.Contains(bufText(m, demo), "bob·b0b0") {
		t.Fatalf("bob still shown:\n%s", bufText(m, demo))
	}
	enter(m, "/ignore")
	if !strings.Contains(bufText(m, m.current()), "ignored: bob·b0b0") {
		t.Fatal("list")
	}
	demo.unread = 0
	fb.Inject(model.Message{Buffer: "#demo", Author: FakeBobID, Nick: "bob", Text: "can you hear me"})
	fb.Inject(model.Message{Buffer: model.DMBuffer(FakeBobID), Author: FakeBobID, Nick: "bob", Text: "psst"})
	pump(m, fb)
	if demo.unread != 0 || strings.Contains(bufText(m, demo), "can you hear me") {
		t.Fatalf("ignored message shown (unread %d)", demo.unread)
	}
	if _, b := m.find(model.DMBuffer(FakeBobID)); b != nil {
		t.Fatal("ignored DM opened a buffer")
	}
	enter(m, "/unignore bob")
	pump(m, fb)
	txt := bufText(m, demo)
	if !strings.Contains(txt, "can you hear me") || !strings.Contains(txt, "bob·b0b0") {
		t.Fatalf("history not back after unignore:\n%s", txt)
	}
	enter(m, "/unignore bob")
	if !strings.Contains(bufText(m, m.current()), "not ignored") {
		t.Fatal("unignore twice")
	}
}

func TestNotifyLevels(t *testing.T) {
	m, fb := setupDemo(t, 0)
	m.focusName("#random")
	demo := mustBuf(t, m, "#demo")
	inject := func(text string) {
		fb.Inject(model.Message{Buffer: "#demo", Author: FakeAliceID, Nick: "alice", Text: text})
		pump(m, fb)
	}
	reset := func() { demo.unread, demo.highlight, demo.activity = 0, false, false }

	enter(m, "/notify #demo")
	if !strings.Contains(bufText(m, m.current()), "notify #demo: all") {
		t.Fatalf("show:\n%s", bufText(m, m.current()))
	}
	inject("plain")
	if demo.unread != 1 {
		t.Fatalf("all: unread %d", demo.unread)
	}

	reset()
	enter(m, "/notify #demo mentions")
	pump(m, fb)
	if demo.notifyLevel() != chat.NotifyMentions || fb.NotifyLevel("#demo") != chat.NotifyMentions {
		t.Fatal("level not set")
	}
	inject("plain")
	if demo.unread != 0 || !demo.activity {
		t.Fatalf("mentions, plain: unread %d activity %v", demo.unread, demo.activity)
	}
	inject("hey me, look")
	if demo.unread != 1 || !demo.highlight {
		t.Fatalf("mentions, mention: unread %d hl %v", demo.unread, demo.highlight)
	}
	if row := stripANSI(m.sidebarRows(m.layout())[1]); !strings.Contains(row, "~#demo") {
		t.Fatalf("sidebar row %q", row)
	}

	reset()
	enter(m, "/notify 2 none") // by sidebar number
	pump(m, fb)
	if demo.notifyLevel() != chat.NotifyNone {
		t.Fatal("none not set")
	}
	inject("hey me, again")
	m.addLine("#demo", itemNotice, "some notice")
	if demo.unread != 0 || demo.highlight || demo.activity {
		t.Fatalf("none: unread %d hl %v act %v", demo.unread, demo.highlight, demo.activity)
	}
	row := m.sidebarRows(m.layout())[1]
	if !strings.Contains(stripANSI(row), "-#demo") {
		t.Fatalf("sidebar row %q", stripANSI(row))
	}
	_ = lipgloss.Width(row)

	// a buffer opened later picks up the stored level
	if _, err := fb.SetNotifyLevel("#later", chat.NotifyNone); err != nil {
		t.Fatal(err)
	}
	enter(m, "/join #later")
	pump(m, fb)
	if b := mustBuf(t, m, "#later"); b.notifyLevel() != chat.NotifyNone {
		t.Fatal("stored level not used")
	}

	m.focus(0)
	enter(m, "/notify")
	if !strings.Contains(bufText(m, m.status()), "/notify works for channels and DMs") {
		t.Fatal("status buffer")
	}
}
