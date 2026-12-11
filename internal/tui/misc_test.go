package tui

import (
	"bytes"
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/thegriglat/meshirc/internal/chat"
	"github.com/thegriglat/meshirc/internal/model"
)

func TestParseMiscCommands(t *testing.T) {
	for line, want := range map[string]Command{
		"/away":                     {Kind: CmdAway},
		"/away  gone  fishing ":     {Kind: CmdAway, Text: "gone  fishing"},
		"/back":                     {Kind: CmdAway},
		"/ping":                     {Kind: CmdPing},
		"/ping alice":               {Kind: CmdPing, Target: "alice"},
		"/retry":                    {Kind: CmdRetry},
		"/retry dev":                {Kind: CmdRetry, Channel: "#dev"},
		"/set":                      {Kind: CmdSet},
		"/set Bell":                 {Kind: CmdSet, Target: "bell"},
		"/set bell on":              {Kind: CmdSet, Target: "bell", Text: "on", N: 1},
		"/set highlight a, b c":     {Kind: CmdSet, Target: "highlight", Text: "a, b c", N: 1},
		"/set downloads -":          {Kind: CmdSet, Target: "downloads", N: 1},
		"/set autofetch   20   ":    {Kind: CmdSet, Target: "autofetch", Text: "20", N: 1},
		"/set highlight -,x":        {Kind: CmdSet, Target: "highlight", Text: "-,x", N: 1},
		"/set nosuchkey but parsed": {Kind: CmdSet, Target: "nosuchkey", Text: "but parsed", N: 1},
	} {
		got, err := ParseCommand(line)
		if err != nil {
			t.Errorf("%q: %v", line, err)
			continue
		}
		if got.Kind != want.Kind || got.Text != want.Text || got.Target != want.Target ||
			got.Channel != want.Channel || got.N != want.N {
			t.Errorf("%q: got %+v, want %+v", line, got, want)
		}
	}
	for _, line := range []string{"/back now", "/ping a b", "/retry #a #b"} {
		if _, err := ParseCommand(line); err == nil {
			t.Errorf("%q accepted", line)
		}
	}
}

func TestAwayCommand(t *testing.T) {
	m, fb := setupDemo(t, 0)
	enter(m, "/away lunch")
	pump(m, fb)
	if m.misc.away != "lunch" || fb.Away() != "lunch" {
		t.Fatalf("away: model %q, backend %q", m.misc.away, fb.Away())
	}
	if !strings.Contains(stripANSI(m.statusBar(m.width)), "away") {
		t.Fatalf("status bar: %q", stripANSI(m.statusBar(m.width)))
	}
	if !strings.Contains(bufText(m, m.current()), "you are marked as away: lunch") {
		t.Fatal(bufText(m, m.current()))
	}
	enter(m, "/away")
	pump(m, fb)
	if m.misc.away != "" || strings.Contains(stripANSI(m.statusBar(m.width)), "away") {
		t.Fatalf("still away: %q / %q", m.misc.away, stripANSI(m.statusBar(m.width)))
	}
	if !strings.Contains(bufText(m, m.current()), "no longer marked as away") {
		t.Fatal(bufText(m, m.current()))
	}
	// a peer's change is a line in the buffer it was learned in
	fb.SetPeerAway("#demo", FakeAliceID, "brb")
	pump(m, fb)
	if text, ok := fb.PeerAway(FakeAliceID); !ok || text != "brb" {
		t.Fatal("PeerAway")
	}
	_, demo := m.find("#demo")
	if txt := bufText(m, demo); !strings.Contains(txt, "alice·a11c is away: brb") {
		t.Fatal(txt)
	}
	fb.SetPeerAway("#demo", FakeAliceID, "")
	pump(m, fb)
	if txt := bufText(m, demo); !strings.Contains(txt, "alice·a11c is back") {
		t.Fatal(txt)
	}
	// in a DM going away is the automatic reply's line, back is printed
	fb.SetPeerAway("@"+FakeAliceID, FakeAliceID, "zzz")
	fb.SetPeerAway("@"+FakeAliceID, FakeAliceID, "")
	pump(m, fb)
	_, dm := m.find("@" + FakeAliceID)
	if dm == nil {
		t.Fatal("no DM buffer")
	}
	if txt := bufText(m, dm); strings.Contains(txt, "is away") || !strings.Contains(txt, "alice·a11c is back") {
		t.Fatal(txt)
	}
}

func TestPingCommand(t *testing.T) {
	m, fb := setupDemo(t, 0)
	enter(m, "/ping alice")
	if txt := bufText(m, m.current()); !strings.Contains(txt, "pong from alice·a11c: 42 ms (direct)") {
		t.Fatal(txt)
	}
	enter(m, "/ping bob")
	txt := bufText(m, m.current())
	if !strings.Contains(txt, "no connection to bob·b0b0, connecting…") ||
		!strings.Contains(txt, "no connection to bob·b0b0 (offline?)") {
		t.Fatal(txt)
	}
	if !strings.Contains(strings.Join(fb.Calls, "\n"), "Ping "+FakeBobID+" true") {
		t.Fatalf("no connecting ping: %v", fb.Calls)
	}
	enter(m, "/ping nobody")
	if !strings.Contains(bufText(m, m.current()), "unknown peer") {
		t.Fatal(bufText(m, m.current()))
	}
	// without a nick: the peer of the DM buffer
	_, _ = fb.Msg(context.Background(), "alice", "hi")
	pump(m, fb)
	m.focusName(model.DMBuffer(FakeAliceID))
	enter(m, "/ping")
	if !strings.Contains(bufText(m, m.current()), "pong from alice") {
		t.Fatal(bufText(m, m.current()))
	}
}

func TestRetryCommand(t *testing.T) {
	m, fb := setupDemo(t, 0)
	enter(m, "/retry #demo")
	txt := bufText(m, m.current())
	if !strings.Contains(txt, "searching for peers in #demo…") || !strings.Contains(txt, "#demo: found 2 peers") {
		t.Fatal(txt)
	}
	enter(m, "/retry")
	if txt := bufText(m, m.current()); !strings.Contains(txt, "searching for peers in all channels…") {
		t.Fatal(txt)
	}
	enter(m, "/retry #nope")
	if !strings.Contains(bufText(m, m.current()), "not in #nope") {
		t.Fatal(bufText(m, m.current()))
	}
	_ = fb
}

func TestSetCommand(t *testing.T) {
	var bell bytes.Buffer
	old := bellOut
	bellOut = &bell
	t.Cleanup(func() { bellOut = old })

	m, fb := setupDemo(t, 0)
	send(m, tea.WindowSizeMsg{Width: 200, Height: 40})
	enter(m, "/set")
	txt := bufText(m, m.current())
	for _, k := range chat.SettingKeys() {
		if !strings.Contains(txt, "  "+k) {
			t.Fatalf("/set lacks %s:\n%s", k, txt)
		}
	}
	enter(m, "/set colour red")
	if txt := bufText(m, m.current()); !strings.Contains(txt, `unknown setting "colour" (known: highlight, bell, downloads, autofetch, art)`) {
		t.Fatal(txt)
	}
	enter(m, "/set bell maybe")
	if !strings.Contains(bufText(m, m.current()), "want on or off") {
		t.Fatal(bufText(m, m.current()))
	}
	enter(m, "/set autofetch lots")
	if !strings.Contains(bufText(m, m.current()), "autofetch: want a size in MB") {
		t.Fatal(bufText(m, m.current()))
	}
	enter(m, "/set autofetch 20")
	enter(m, "/set autofetch")
	if !strings.Contains(bufText(m, m.current()), "autofetch = 20") {
		t.Fatal(bufText(m, m.current()))
	}
	enter(m, "/set autofetch -")
	if v, _ := fb.Setting(chat.SettingAutofetch); v != "50" {
		t.Fatalf("reset: %q", v)
	}

	// highlight words mark messages like a mention of the own nick
	enter(m, "/set highlight Deploy, on call")
	if v, _ := fb.Setting(chat.SettingHighlight); v != "Deploy,on call" {
		t.Fatalf("saved %q", v)
	}
	demo := mustBuf(t, m, "#demo")
	fb.Inject(model.Message{Buffer: "#demo", Author: FakeBobID, Nick: "bob", Text: "redeployed"})
	pump(m, fb)
	if demo.highlight || bell.Len() != 0 {
		t.Fatal("partial word highlighted")
	}
	fb.Inject(model.Message{Buffer: "#demo", Author: FakeBobID, Nick: "bob", Text: "who is ON CALL today?"})
	pump(m, fb)
	if !demo.highlight || !demo.items[len(demo.items)-1].highlight {
		t.Fatal("highlight word not highlighted")
	}
	if !m.isHighlight("time to deploy!") || m.isHighlight("nothing") {
		t.Fatal("isHighlight")
	}
	if bell.Len() != 0 {
		t.Fatal("bell rang while off")
	}

	// bell: mentions and DMs not in view; a fresh model loads the setting
	enter(m, "/set bell on")
	if !m.misc.bell {
		t.Fatal("bell not applied")
	}
	if m2 := newModel(fb, false); !m2.misc.bell || len(m2.misc.highlight) != 2 {
		t.Fatalf("settings not loaded: %+v", m2.misc)
	}
	fb.Inject(model.Message{Buffer: "#demo", Author: FakeBobID, Nick: "bob", Text: "deploy done"})
	pump(m, fb)
	if bell.String() != "\a" {
		t.Fatalf("bell %q after a mention elsewhere", bell.String())
	}
	m.focusName("#demo")
	fb.Inject(model.Message{Buffer: "#demo", Author: FakeBobID, Nick: "bob", Text: "deploy again"})
	fb.Inject(model.Message{Buffer: "#demo", Author: FakeBobID, Nick: "bob", Text: "plain"})
	pump(m, fb)
	if bell.Len() != 1 {
		t.Fatal("bell for the buffer in view")
	}
	send(m, tea.BlurMsg{})
	fb.Inject(model.Message{Buffer: "#demo", Author: FakeBobID, Nick: "bob", Text: "deploy, are you there?"})
	fb.Inject(model.Message{Buffer: "#demo", Author: FakeBobID, Nick: "bob", Text: "plain again"})
	pump(m, fb)
	if bell.Len() != 2 {
		t.Fatalf("bell count %d with the window unfocused", bell.Len())
	}
	send(m, tea.FocusMsg{})
	fb.Inject(model.Message{Buffer: model.DMBuffer(FakeAliceID), Author: FakeAliceID, Nick: "alice", Text: "psst"})
	pump(m, fb)
	if bell.Len() != 3 {
		t.Fatalf("bell count %d after a DM elsewhere", bell.Len())
	}
	_ = fb.Send(context.Background(), "#demo", "text", "deploy myself")
	pump(m, fb)
	if bell.Len() != 3 {
		t.Fatal("bell for an own message")
	}
}
