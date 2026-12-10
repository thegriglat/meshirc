package tui

import (
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/thegriglat/meshirc/internal/chat"
	"github.com/thegriglat/meshirc/internal/model"
)

func TestParseTopicCommands(t *testing.T) {
	tests := []struct {
		in      string
		want    Command
		wantErr string
	}{
		{"/topic", Command{Kind: CmdTopic}, ""},
		{"/topic   ", Command{Kind: CmdTopic}, ""},
		{"/topic  hello   world ", Command{Kind: CmdTopic, Text: "hello   world"}, ""},
		{"/TOPIC #not-a-channel arg", Command{Kind: CmdTopic, Text: "#not-a-channel arg"}, ""},
		{"/topic -", Command{Kind: CmdTopic, Clear: true}, ""},
		{"/topic - x", Command{Kind: CmdTopic, Text: "- x"}, ""},
		{"/close", Command{Kind: CmdClose}, ""},
		{"/close @bob", Command{Kind: CmdClose, Target: "@bob"}, ""},
		{"/close a b", Command{}, "usage: /close"},
		{"/query bob", Command{Kind: CmdQuery, Target: "bob"}, ""},
		{"/query bob·b0b0", Command{Kind: CmdQuery, Target: "bob·b0b0"}, ""},
		{"/query", Command{}, "usage: /query"},
		{"/query bob hi there", Command{Kind: CmdMsg, Target: "bob", Text: "hi there"}, ""},
	}
	for _, tt := range tests {
		got, err := ParseCommand(tt.in)
		if tt.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("%q: err %v, want %q", tt.in, err, tt.wantErr)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%q: got %+v, %v; want %+v", tt.in, got, err, tt.want)
		}
	}
	help := strings.Join(helpLines, "\n")
	for _, name := range []string{"topic", "query", "close"} {
		if !strings.Contains(help, "/"+name) {
			t.Errorf("/%s not in /help", name)
		}
		if _, err := ParseCommand("/" + name); err != nil && !strings.Contains(err.Error(), "usage") {
			t.Errorf("/%s: %v", name, err)
		}
	}
}

func TestTopicCommand(t *testing.T) {
	m, fb := setupDemo(t, 3)
	demo := mustBuf(t, m, "#demo")
	if demo.topic == nil || !strings.HasPrefix(demo.topic.Text, "demo channel") {
		t.Fatalf("demo topic not loaded: %+v", demo.topic)
	}
	m.focusName("#demo")
	enter(m, "/topic")
	if s := bufText(m, demo); !strings.Contains(s, "topic of #demo: demo channel") || !strings.Contains(s, "set by alice·a11c") {
		t.Fatalf("/topic output:\n%s", s)
	}

	enter(m, "/topic  new and shiny ")
	pump(m, fb)
	if got := fb.Calls[len(fb.Calls)-1]; got != "SetTopic #demo new and shiny" {
		t.Fatalf("call %q", got)
	}
	if demo.topic == nil || demo.topic.Text != "new and shiny" {
		t.Fatalf("topic not applied: %+v", demo.topic)
	}
	if s := bufText(m, demo); !strings.Contains(s, "me·5e1f set the topic: new and shiny") {
		t.Fatalf("timeline:\n%s", s)
	}
	if rows := plainRows(m); !strings.Contains(rows[0], "#demo  new and shiny") {
		t.Fatalf("header %q", rows[0])
	}

	enter(m, "/topic -")
	pump(m, fb)
	if demo.topic == nil || demo.topic.Text != "" {
		t.Fatalf("topic not removed: %+v", demo.topic)
	}
	if s := bufText(m, demo); !strings.Contains(s, "me·5e1f removed the topic") {
		t.Fatalf("timeline:\n%s", s)
	}
	enter(m, "/topic")
	if s := bufText(m, demo); !strings.Contains(s, "no topic in #demo (removed by me·5e1f") {
		t.Fatalf("/topic after removal:\n%s", s)
	}
	if rows := plainRows(m); strings.Contains(rows[0], "shiny") {
		t.Fatalf("header still has the topic: %q", rows[0])
	}

	// a topic set by someone else arrives as events
	other := model.Message{ID: "x1", Buffer: "#random", Author: FakeBobID, Nick: "bob", Kind: model.KindTopic, Text: "random stuff", Clock: 9}
	send(m, eventMsg{chat.Event{Type: chat.EvTopic, Buffer: "#random", Msg: &other}})
	if r := mustBuf(t, m, "#random"); r.topic == nil || r.topic.Text != "random stuff" {
		t.Fatalf("#random topic %+v", r.topic)
	}

	// not in DMs or the status buffer
	m.focus(0)
	enter(m, "/topic hi")
	if s := bufText(m, m.status()); !strings.Contains(s, "/topic works in a channel buffer") {
		t.Fatalf("status:\n%s", s)
	}
}

func TestHeaderTopicFits(t *testing.T) {
	m, fb := setupDemo(t, 5)
	m.focusName("#demo")
	enter(m, "/topic "+strings.Repeat("long topic words ", 30))
	pump(m, fb)
	for _, sz := range [][2]int{{1, 1}, {10, 3}, {30, 5}, {45, 6}, {60, 8}, {80, 24}, {200, 10}} {
		send(m, tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		checkView(t, m, sz[0], sz[1])
	}
	send(m, tea.WindowSizeMsg{Width: 80, Height: 24})
	row := plainRows(m)[0]
	if !strings.Contains(row, "#demo  long topic") || !strings.Contains(row, "…") || !strings.HasSuffix(strings.TrimRight(row, " "), "known") {
		t.Fatalf("header %q", row)
	}
	// narrow: the name and the count stay, the topic goes
	send(m, tea.WindowSizeMsg{Width: 40, Height: 10})
	checkView(t, m, 40, 10)
}

func TestQueryAndClose(t *testing.T) {
	m, fb := setupDemo(t, 3)
	enter(m, "/query bob")
	pump(m, fb)
	dm := model.DMBuffer(FakeBobID)
	if m.current().name != dm {
		t.Fatalf("current %q, buffers %v", m.current().name, names(m))
	}
	for _, c := range fb.Calls {
		if strings.HasPrefix(c, "Msg ") {
			t.Fatalf("query sent something: %v", fb.Calls)
		}
	}
	enter(m, "/query nobody")
	if s := bufText(m, m.current()); !strings.Contains(s, "unknown peer") {
		t.Fatalf("unknown nick:\n%s", s)
	}

	// /close in the DM closes it
	enter(m, "/close")
	if _, b := m.find(dm); b != nil {
		t.Fatalf("DM not closed: %v", names(m))
	}
	// a new message from bob opens it again
	fb.Inject(model.Message{Buffer: dm, Author: FakeBobID, Nick: "bob", Text: "you there?"})
	pump(m, fb)
	if b := mustBuf(t, m, dm); b.unread != 1 {
		t.Fatalf("reopened DM unread %d", b.unread)
	}

	// /close by name from elsewhere
	m.focusName("#demo")
	enter(m, "/close bob")
	if _, b := m.find(dm); b != nil {
		t.Fatalf("DM not closed by nick: %v", names(m))
	}
	if m.current().name != "#demo" {
		t.Fatalf("focus moved to %q", m.current().name)
	}

	// channels and status are not closed
	enter(m, "/close")
	if s := bufText(m, m.current()); !strings.Contains(s, "use /leave #demo") {
		t.Fatalf("channel close:\n%s", s)
	}
	enter(m, "/close status")
	if s := bufText(m, m.current()); !strings.Contains(s, "status buffer cannot be closed") {
		t.Fatalf("status close:\n%s", s)
	}
	enter(m, "/close @nobody")
	if s := bufText(m, m.current()); !strings.Contains(s, "no buffer @nobody") {
		t.Fatalf("unknown buffer:\n%s", s)
	}
	mustBuf(t, m, "#demo")
}
