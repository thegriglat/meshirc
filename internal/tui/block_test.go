package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/thegriglat/meshirc/internal/model"
)

func injectBlock(m *Model, fb *FakeBackend, text string) {
	fb.Inject(model.Message{Buffer: "#demo", Author: FakeBobID, Nick: "bob", Kind: model.KindBlock, Text: text})
	pump(m, fb)
}

func numbered(n int) string {
	var ls []string
	for i := 1; i <= n; i++ {
		ls = append(ls, fmt.Sprintf("art line %02d", i))
	}
	return strings.Join(ls, "\n")
}

// rowWith returns the screen row containing s, or -1.
func rowWith(m *Model, s string) int {
	for y, r := range plainRows(m) {
		if strings.Contains(r, s) {
			return y
		}
	}
	return -1
}

func clickRow(t *testing.T, m *Model, s string) {
	t.Helper()
	y := rowWith(m, s)
	if y < 0 {
		t.Fatalf("no row with %q:\n%s", s, strings.Join(plainRows(m), "\n"))
	}
	send(m, click(m.layout().tlX+30, y))
}

func TestBlockRenderAsIs(t *testing.T) {
	m, fb := setupDemo(t, 0)
	m.focusName("#demo")
	send(m, tea.WindowSizeMsg{Width: 150, Height: 30})
	long := strings.Repeat("=", 120)
	injectBlock(m, fb, "  /\\_/\\   see https://example.com and `code` #chan :)\n ( o.o )\n"+long+"\n  > ^ <")
	rows := plainRows(m)
	y := rowWith(m, "/\\_/\\")
	if y < 0 {
		t.Fatalf("no block:\n%s", strings.Join(rows, "\n"))
	}
	l := m.layout()
	tl := func(row string) string { return string([]rune(row)[l.tlX : l.tlX+l.tlW]) }
	first := tl(rows[y])
	if !strings.Contains(first, "bob·b0b0 │   /\\_/\\   see https://example.com and `code` #chan :)") {
		t.Fatalf("first row %q", first)
	}
	// same indent under the nick column, spaces kept
	col := len([]rune(first[:strings.Index(first, "│")])) + 2
	for i, want := range []string{" ( o.o )", "", "  > ^ <"} {
		r := []rune(tl(rows[y+1+i]))
		if r[col-2] != '│' {
			t.Fatalf("row %d not indented: %q", i+1, string(r))
		}
		got := strings.TrimRight(string(r[col:]), " ")
		if i == 1 {
			if !strings.HasSuffix(got, "=>") || len(r) != l.tlW {
				t.Fatalf("long line not cut with >: %q", got)
			}
			if n := strings.Count(got, "="); n != l.tlW-col-1 {
				t.Fatalf("cut line keeps %d of %d cells", n, l.tlW-col-1)
			}
			continue
		}
		if got != want {
			t.Fatalf("row %d = %q, want %q", i+1, got, want)
		}
	}
	// no markup: the raw row has no URL/code styling around the text
	var raw string
	for _, l := range m.bufferLines(m.current()) {
		if strings.Contains(stripANSI(l), "example.com") {
			raw = l
		}
	}
	if !strings.Contains(raw, "https://example.com and `code` #chan :)") {
		t.Fatalf("block text styled piecewise: %q", raw)
	}
	// clicking a #chan in a block does nothing
	before := len(m.buffers)
	clickRow(t, m, "example.com")
	if len(m.buffers) != before || m.current().name != "#demo" {
		t.Fatal("click in a block followed a link")
	}
}

func TestBlockFold(t *testing.T) {
	m, fb := setupDemo(t, 0)
	m.focusName("#demo")
	send(m, tea.WindowSizeMsg{Width: 200, Height: 50})
	injectBlock(m, fb, numbered(12))
	txt := bufText(m, m.current())
	if !strings.Contains(txt, "art line 06") || strings.Contains(txt, "art line 07") ||
		!strings.Contains(txt, "[+6 lines — click to expand]") {
		t.Fatalf("not folded:\n%s", txt)
	}
	clickRow(t, m, "click to expand")
	txt = bufText(m, m.current())
	if !strings.Contains(txt, "art line 12") || !strings.Contains(txt, "[click to collapse]") {
		t.Fatalf("not expanded:\n%s", txt)
	}
	clickRow(t, m, "art line 03") // a plain row does not toggle
	if !strings.Contains(bufText(m, m.current()), "art line 12") {
		t.Fatal("plain row click folded the block")
	}
	clickRow(t, m, "click to collapse")
	if strings.Contains(bufText(m, m.current()), "art line 07") {
		t.Fatal("not folded again")
	}
	// 8 lines do not fold
	injectBlock(m, fb, numbered(8))
	if !strings.Contains(bufText(m, m.current()), "art line 08") {
		t.Fatal("8-line block folded")
	}

	// on: everything; off: one line
	enter(m, "/set art on")
	pump(m, fb)
	if m.artMode != artOn || !strings.Contains(bufText(m, m.current()), "art line 12") ||
		strings.Contains(bufText(m, m.current()), "click to") {
		t.Fatalf("art on (%s):\n%s", m.artMode, bufText(m, m.current()))
	}
	enter(m, "/set art off")
	pump(m, fb)
	txt = bufText(m, m.current())
	if m.artMode != artOff || strings.Contains(txt, "art line") ||
		!strings.Contains(txt, "[block from bob, 12 lines — click to show]") ||
		!strings.Contains(txt, "[block from bob, 8 lines — click to show]") {
		t.Fatalf("art off:\n%s", txt)
	}
	clickRow(t, m, "12 lines — click to show")
	txt = bufText(m, m.current())
	if !strings.Contains(txt, "art line 12") || !strings.Contains(txt, "[click to hide]") {
		t.Fatalf("shown:\n%s", txt)
	}
	if err := m.setArtMode("sideways"); err == nil {
		t.Fatal("bad mode accepted")
	}
}

func TestBlockPaste(t *testing.T) {
	m, fb := setupDemo(t, 0)
	m.focusName("#demo")
	send(m, tea.WindowSizeMsg{Width: 200, Height: 50})
	paste := func(s string) { send(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s), Paste: true}) }

	paste("one\r\n\ttwo\nthree\n")
	if m.ask == nil || m.ask.prompt != "send 3 lines as a block? Enter - yes, Esc - no" {
		t.Fatalf("ask %+v", m.ask)
	}
	if y := rowWith(m, "send 3 lines as a block?"); y < 0 {
		t.Fatalf("prompt row %d", y)
	}
	send(m, key(tea.KeyEnter))
	pump(m, fb)
	if !strings.Contains(strings.Join(fb.Calls, "\n"), "Send #demo block one\n        two\nthree") {
		t.Fatalf("calls %q", fb.Calls)
	}
	if !strings.Contains(bufText(m, m.current()), "│         two") {
		t.Fatal(bufText(m, m.current()))
	}

	n := len(fb.Calls)
	paste("a\nb")
	send(m, key(tea.KeyEsc))
	if m.ask != nil || m.input.Value() != "a b" || len(fb.Calls) != n {
		t.Fatalf("Esc: input %q", m.input.Value())
	}
	m.input.SetValue("")

	// one line (with a trailing newline) is a normal paste
	paste("just text\n")
	if m.ask != nil {
		t.Fatal("asked for a one-line paste")
	}
	m.input.SetValue("")

	// too wide: an error, pasted as one line
	paste("x\n" + strings.Repeat("w", model.MaxBlockCols+1))
	if m.ask != nil || !strings.Contains(bufText(m, m.current()), "cannot send the paste as a block") {
		t.Fatal("too wide paste")
	}
	m.input.SetValue("")

	// the status buffer has nowhere to send a block
	m.focus(0)
	paste("a\nb")
	if m.ask != nil {
		t.Fatal("asked in status")
	}
	m.input.SetValue("")
	m.focusName("#demo")

	// paths of files, one per line: the share question wins
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.txt")
	for _, p := range []string{a, b} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	paste(a + "\n" + b + "\n")
	if m.ask == nil || !strings.HasPrefix(m.ask.prompt, "share 2 files") {
		t.Fatalf("ask %+v", m.ask)
	}
}

func TestArtCommand(t *testing.T) {
	m, fb := setupDemo(t, 0)
	m.focusName("#demo")
	send(m, tea.WindowSizeMsg{Width: 250, Height: 50})
	m.artDir = filepath.Join(t.TempDir(), "art")

	enter(m, "/art")
	txt := bufText(m, m.current())
	if !strings.Contains(txt, "hello") || !strings.Contains(txt, "slap") || !strings.Contains(txt, "does not exist") {
		t.Fatalf("/art list:\n%s", txt)
	}
	enter(m, "/art --init")
	if _, err := os.Stat(filepath.Join(m.artDir, "slap.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.artDir, "slant.txt"), []byte("{me} / {1} / {2}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Tab completes art names after /art, nicks after that
	typeText(m, "/art slap")
	send(m, key(tea.KeyTab))
	if v := m.input.Value(); v != "/art slap " {
		t.Fatalf("Tab: %q", v)
	}
	m.input.SetValue("/art sla")
	m.input.CursorEnd()
	send(m, key(tea.KeyTab))
	first := m.input.Value()
	send(m, key(tea.KeyTab))
	if second := m.input.Value(); first == second || !strings.HasPrefix(first, "/art sla") || !strings.HasPrefix(second, "/art sla") {
		t.Fatalf("cycle: %q %q", first, second)
	}
	m.input.SetValue("")

	enter(m, "/art slap bob")
	pump(m, fb)
	if !strings.Contains(strings.Join(fb.Calls, "\n"), "Send #demo block me slaps bob around a bit with a large trout") {
		t.Fatalf("calls %q", fb.Calls)
	}
	enter(m, "/art slant x")
	if !strings.Contains(bufText(m, m.current()), "art slant needs 2 arguments, got 1: /art slant <1> <2>") {
		t.Fatal(bufText(m, m.current()))
	}
	enter(m, "/art ../etc/passwd")
	if !strings.Contains(bufText(m, m.current()), "invalid art name") {
		t.Fatal(bufText(m, m.current()))
	}
	if err := os.WriteFile(filepath.Join(m.artDir, "box.txt"), []byte("┌─┐\n└─┘\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	enter(m, "/art box")
	pump(m, fb)
	if !strings.Contains(bufText(m, m.current()), "non-ASCII") {
		t.Fatal("no non-ASCII warning")
	}
	m.focus(0)
	enter(m, "/art slap bob")
	if !strings.Contains(bufText(m, m.status()), "join a channel first") {
		t.Fatal("art in status")
	}
}

func TestViewWithBlocks(t *testing.T) {
	m, fb := setupDemo(t, 20)
	m.focusName("#demo")
	injectBlock(m, fb, numbered(12))
	injectBlock(m, fb, strings.Repeat("#", 120)+"\n漢字漢字漢字漢字漢字漢字漢字漢字漢字漢字漢字漢字漢字漢字漢字漢字漢字漢字漢字漢字漢字漢字漢字漢字漢字漢字漢字漢字\nx")
	fb.AddDemoBlock()
	for _, mode := range []string{"collapsed", "on", "off"} {
		if err := m.setArtMode(mode); err != nil {
			t.Fatal(err)
		}
		for _, sz := range [][2]int{{1, 1}, {5, 2}, {12, 4}, {20, 10}, {39, 6}, {45, 12}, {60, 20}, {80, 24}, {100, 30}, {200, 50}} {
			send(m, tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
			checkView(t, m, sz[0], sz[1])
			send(m, key(tea.KeyPgUp))
			checkView(t, m, sz[0], sz[1])
			send(m, key(tea.KeyEnd))
		}
	}
}
