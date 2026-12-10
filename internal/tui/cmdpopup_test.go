package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// TestCommandTable: the table is what ParseCommand accepts and what /help
// shows; every name and alias parses (no "unknown command").
func TestCommandTable(t *testing.T) {
	help := strings.Join(helpLines, "\n")
	seen := map[string]bool{}
	for i := range commands {
		c := &commands[i]
		if len(c.forms) == 0 {
			t.Errorf("/%s: no forms", c.name)
		}
		for _, n := range append([]string{c.name}, c.aliases...) {
			if seen[n] {
				t.Errorf("duplicate name %q", n)
			}
			seen[n] = true
			if lookupCmd(n) != c {
				t.Errorf("lookup %q", n)
			}
			_, err := ParseCommand("/" + n)
			if err != nil && strings.Contains(err.Error(), "unknown command") {
				t.Errorf("/%s is in the table but ParseCommand does not know it", n)
			}
			_, err = ParseCommand("/" + n + " x y")
			if err != nil && strings.Contains(err.Error(), "unknown command") {
				t.Errorf("/%s x y: %v", n, err)
			}
		}
		for _, f := range c.forms {
			if !strings.Contains(help, c.usageOf(f)) || !strings.Contains(help, f.desc) {
				t.Errorf("help lacks %q", c.usageOf(f))
			}
		}
		// bare commands run without arguments
		if _, err := ParseCommand("/" + c.name); (err == nil) != c.bare {
			t.Errorf("/%s alone: err %v, bare %v", c.name, err, c.bare)
		}
	}
	// every command kind ParseCommand produces comes from a table entry
	for _, line := range []string{"/join #a", "/join meshirc://x", "/create #a", "/part", "/nick a", "/msg a b",
		"/me a", "/invite a", "/share /etc/hosts", "/get", "/who", "/id", "/peers", "/help", "/quit", "/clear",
		"/accept", "/open", "/files", "/delete", "/rekey", "/buffer 2", "/link"} {
		c, err := ParseCommand(line)
		if err != nil || c.Kind == CmdText || c.Kind == CmdNone {
			t.Errorf("%q: %v %v", line, c.Kind, err)
		}
		if lookupCmd(strings.TrimPrefix(strings.Fields(line)[0], "/")) == nil {
			t.Errorf("%q not in the table", line)
		}
	}
	for _, l := range helpLines {
		for _, r := range l {
			if r > 0x7e && !strings.ContainsRune("─│▌·…≥", r) {
				t.Errorf("help %q: rune %q", l, r)
			}
		}
	}
}

func TestParseBuffer(t *testing.T) {
	for in, want := range map[string]Command{
		"/2":              {Kind: CmdBuffer, Num: 2},
		"/12":             {Kind: CmdBuffer, Num: 12},
		"/buffer 3":       {Kind: CmdBuffer, Num: 3},
		"/buffer #random": {Kind: CmdBuffer, Target: "#random"},
		"/buf rand":       {Kind: CmdBuffer, Target: "rand"},
	} {
		got, err := ParseCommand(in)
		if err != nil || got.Kind != want.Kind || got.Num != want.Num || got.Target != want.Target {
			t.Errorf("%q: %+v %v", in, got, err)
		}
	}
	for _, in := range []string{"/0", "/2 x", "/buffer", "/buffer 0", "/buffer a b"} {
		if _, err := ParseCommand(in); err == nil || !strings.Contains(err.Error(), "usage") {
			t.Errorf("%q: %v", in, err)
		}
	}
}

func cmdNames(cs []*cmdSpec) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.name)
	}
	return out
}

func TestCmdPopupOpenFilter(t *testing.T) {
	m, _ := setupDemo(t, 0)
	typeKeys(m, "/")
	p := m.layout().cmd
	if !p.ok || len(p.cands) != len(commands) || p.rows != pickerMaxRows {
		t.Fatalf("/: %+v", p)
	}
	rows := plainRows(m)
	if !strings.Contains(rows[p.y+1], "/join #chan [secret]") || !strings.Contains(rows[p.y+1], "join a public") {
		t.Fatalf("first row %q", rows[p.y+1])
	}
	typeKeys(m, "jo")
	if got := cmdNames(m.layout().cmd.cands); strings.Join(got, ",") != "join" {
		t.Fatalf("/jo -> %v", got)
	}
	m.input.SetValue("")
	typeKeys(m, "/q")
	if got := cmdNames(m.layout().cmd.cands); strings.Join(got, ",") != "quit,query" {
		t.Fatalf("/q -> %v (exact alias first, then name prefix)", got)
	}
	// not a command word: no popup
	for _, s := range []string{"/2", "//", "/home/", "hi /", "/join "} {
		m.input.SetValue("")
		typeKeys(m, s)
		if m.layout().cmd.ok {
			t.Errorf("%q: popup open", s)
		}
	}
	// no match: no popup, Enter reports the unknown command
	m.input.SetValue("")
	typeKeys(m, "/zz")
	if m.layout().cmd.ok {
		t.Fatal("/zz: popup")
	}
	send(m, key(tea.KeyEnter))
	if !strings.Contains(bufText(m, m.current()), "unknown command /zz") {
		t.Fatal("/zz not run")
	}
	// history recall of a command line does not open it (Up stays history)
	m.input.SetValue("")
	typeKeys(m, "/qu")
	send(m, key(tea.KeyEsc))
	m.input.SetValue("")
	send(m, key(tea.KeyUp))
	if v := m.input.Value(); v != "/zz" || m.layout().cmd.ok {
		t.Fatalf("history: %q open %v", v, m.layout().cmd.ok)
	}
}

func TestCmdPopupInsert(t *testing.T) {
	m, fb := setupDemo(t, 0)
	send(m, alt('2'))
	n := len(fb.Calls)
	typeKeys(m, "/inv")
	send(m, key(tea.KeyTab))
	if v := m.input.Value(); v != "/invite " || m.layout().cmd.ok {
		t.Fatalf("tab: %q", v)
	}
	// the syntax hint replaces the list
	l := m.layout()
	if l.cmd.hint != "/invite nick|meshirc://id/… [#chan] | age1… [#chan]" {
		t.Fatalf("hint %q", l.cmd.hint)
	}
	if rows := plainRows(m); !strings.Contains(rows[l.cmd.hintY], "/invite nick|meshirc://id/… [#chan]") {
		t.Fatalf("hint not drawn: %q", rows[l.cmd.hintY])
	}
	// Enter on an incomplete command inserts the selection, does not run
	m.input.SetValue("")
	typeKeys(m, "/jo")
	send(m, key(tea.KeyEnter))
	if v := m.input.Value(); v != "/join " || len(fb.Calls) != n {
		t.Fatalf("enter /jo: %q calls %v", v, fb.Calls[n:])
	}
	// exact name that needs arguments: completed, not run (no usage error)
	m.input.SetValue("")
	typeKeys(m, "/join")
	send(m, key(tea.KeyEnter))
	if v := m.input.Value(); v != "/join " || strings.Contains(bufText(m, m.current()), "usage") {
		t.Fatalf("enter /join: %q", v)
	}
	// Down then Enter inserts the second match
	m.input.SetValue("")
	typeKeys(m, "/p")
	send(m, key(tea.KeyDown))
	send(m, key(tea.KeyEnter))
	if v := m.input.Value(); v != "/ping " { // /part, /ping, /peers in table order
		t.Fatalf("down enter: %q", v)
	}
	// an exact command without arguments runs
	m.input.SetValue("")
	typeKeys(m, "/peers")
	send(m, key(tea.KeyEnter))
	if m.input.Value() != "" || !strings.Contains(bufText(m, m.current()), "meshirc peers") {
		t.Fatalf("/peers not run: %q", m.input.Value())
	}
	typeKeys(m, "/quit")
	send(m, key(tea.KeyEnter))
	if !m.quitting {
		t.Fatal("/quit + Enter did not quit")
	}
}

func TestCmdPopupAlias(t *testing.T) {
	m, _ := setupDemo(t, 0)
	typeKeys(m, "/q")
	send(m, key(tea.KeyEnter))
	if !m.quitting {
		t.Fatal("/q + Enter did not quit")
	}
}

func TestCmdPopupEscAndNav(t *testing.T) {
	m, _ := setupDemo(t, 0)
	send(m, alt('2'))
	cur := m.cur
	typeKeys(m, "/")
	send(m, key(tea.KeyCtrlN))
	send(m, key(tea.KeyDown))
	if m.cur != cur || m.cmdSel(len(commands)) != 2 {
		t.Fatalf("ctrl+n: cur %d sel %d", m.cur, m.cmdp.sel)
	}
	send(m, key(tea.KeyUp))
	send(m, key(tea.KeyUp))
	send(m, key(tea.KeyUp))
	p := m.layout().cmd
	if m.cmdp.sel != len(commands)-1 || m.cmdp.sel < p.off || m.cmdp.sel >= p.off+p.rows {
		t.Fatalf("wrap: sel %d off %d", m.cmdp.sel, p.off)
	}
	rows := plainRows(m)
	if !strings.Contains(rows[p.y+p.h-1], fmt.Sprintf(" %d/%d ", len(commands), len(commands))) {
		t.Fatalf("bottom %q", rows[p.y+p.h-1])
	}
	send(m, key(tea.KeyEsc))
	if m.layout().cmd.ok || m.input.Value() != "/" {
		t.Fatal("esc did not close")
	}
	typeKeys(m, "jo") // stays closed for this word
	if m.layout().cmd.ok {
		t.Fatal("reopened")
	}
	send(m, key(tea.KeyCtrlN)) // buffer switching is back
	if m.cur == cur {
		t.Fatal("ctrl+n did not switch")
	}
	m.input.SetValue("")
	typeKeys(m, "x")
	send(m, key(tea.KeyBackspace))
	typeKeys(m, "/jo")
	if !m.layout().cmd.ok {
		t.Fatal("not reopened after the line was cleared")
	}
}

func TestCmdPopupMouse(t *testing.T) {
	m, _ := setupDemo(t, 40)
	typeKeys(m, "/")
	p := m.layout().cmd
	if !p.ok || p.y+p.h != m.layout().mainY+m.layout().mainH || p.x < m.layout().tlX {
		t.Fatalf("geometry %+v", p)
	}
	send(m, wheel(p.x+2, p.y+2, false))
	if m.layout().cmd.off != 1 {
		t.Fatalf("wheel: off %d", m.layout().cmd.off)
	}
	if m.current().scroll != 0 {
		t.Fatal("timeline scrolled")
	}
	send(m, click(p.x+3, p.y+2)) // 2nd visible row: commands[2]
	if v := m.input.Value(); v != "/"+commands[2].name+" " {
		t.Fatalf("click: %q", v)
	}
}

func TestCmdPopupView(t *testing.T) {
	m, fb := setupDemo(t, 40)
	manyChannels(t, m, fb, 25)
	m.focusName("#demo")
	sizes := [][2]int{{1, 1}, {2, 1}, {1, 2}, {5, 2}, {10, 3}, {12, 4}, {8, 5}, {20, 6}, {39, 4}, {40, 5}, {41, 6},
		{45, 3}, {60, 8}, {80, 24}, {100, 30}, {300, 80}, {20, 100}, {30, 12}}
	for _, in := range []string{"/", "/p", "/invite ", "/join #x y"} {
		for _, sz := range sizes {
			send(m, tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
			m.input.SetValue("")
			typeKeys(m, in)
			checkView(t, m, sz[0], sz[1])
			if p := m.layout().cmd; p.ok && (p.x < 0 || p.x+p.w > sz[0] || p.y < 0 || p.y+p.h > sz[1]-1) {
				t.Errorf("%v %q: popup %+v off screen", sz, in, p)
			}
			send(m, key(tea.KeyCtrlP))
			checkView(t, m, sz[0], sz[1])
			m.current().scroll = 5 // with the "below" badge too
			checkView(t, m, sz[0], sz[1])
			m.current().scroll = 0
		}
	}
}

func TestCompleteCmdChan(t *testing.T) {
	m, fb := setupDemo(t, 0)
	send(m, alt('2'))
	tab := func(in, want string) {
		t.Helper()
		m.input.SetValue(in)
		m.input.CursorEnd()
		m.cmdp.hidden = true // the popup takes Tab otherwise
		send(m, key(tea.KeyTab))
		m.cmdp.hidden = false
		if v := m.input.Value(); v != want {
			t.Errorf("%q + Tab = %q, want %q", in, v, want)
		}
	}
	tab("/inv", "/invite ")
	tab("/INV", "/invite ")
	tab("/zz", "/zz")
	tab("hi #ra", "hi #random ")
	tab("#de", "#demo ")
	tab("/join #r", "/join #random ")
	tab("/part ra", "/part #random ")
	tab("/rekey de", "/rekey #demo ")
	tab("/invite al", "/invite alice ") // nick in the first argument
	tab("/invite alice #ra", "/invite alice #random ")
	tab("#zz", "#zz")
	tab("thanks b", "thanks bob ") // nicks as before
	// several channels cycle
	if err := fb.Join(t.Context(), "#rust", ""); err != nil {
		t.Fatal(err)
	}
	pump(m, fb)
	m.focusName("#demo")
	m.input.SetValue("go #r")
	m.input.CursorEnd()
	send(m, key(tea.KeyTab))
	a := m.input.Value()
	send(m, key(tea.KeyTab))
	b := m.input.Value()
	if a == b || !strings.HasPrefix(a, "go #r") || !strings.HasPrefix(b, "go #r") {
		t.Fatalf("cycle %q %q", a, b)
	}
	// /share paths still complete paths
	dir := filepath.ToSlash(t.TempDir())
	if err := os.WriteFile(dir+"/notes.txt", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	m.input.SetValue("/share " + dir + "/no")
	m.input.CursorEnd()
	send(m, key(tea.KeyTab))
	if v := m.input.Value(); !strings.Contains(v, "notes.txt") {
		t.Fatalf("share: %q", v)
	}
	// the popup's Tab: "/inv" typed then Tab
	m.input.SetValue("")
	typeKeys(m, "/inv")
	send(m, key(tea.KeyTab))
	if v := m.input.Value(); v != "/invite " {
		t.Fatalf("popup tab %q", v)
	}
}

// TestCmdPopupSnapshot logs the demo 100x30 with the popup open
// (go test -v -run CmdPopupSnapshot).
func TestCmdPopupSnapshot(t *testing.T) {
	m, _ := setupDemo(t, 40)
	send(m, alt('2'))
	typeKeys(m, "/")
	send(m, key(tea.KeyDown))
	rows := plainRows(m)
	t.Logf("\n%s", strings.Join(rows, "\n"))
	m.input.SetValue("")
	typeKeys(m, "/invite ")
	t.Logf("\n%s", strings.Join(plainRows(m)[24:], "\n"))
}
