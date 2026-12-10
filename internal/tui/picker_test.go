package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// typeKeys types s one key at a time, like a person (the cursor blink
// commands typing returns are dropped: they only tick).
func typeKeys(m *Model, s string) {
	for _, r := range s {
		k := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}
		if r == ' ' {
			k.Type = tea.KeySpace
		}
		m.Update(k)
	}
}

func TestEmoticonsASCII(t *testing.T) {
	names := map[string]bool{}
	for _, e := range emoticons {
		if e.text == "" {
			t.Errorf("%q: empty", e.name)
		}
		for i := 0; i < len(e.text); i++ {
			if c := e.text[i]; c < 0x20 || c > 0x7e {
				t.Errorf("%q: byte %#x is not printable ASCII", e.text, c)
			}
		}
		if names[e.name] {
			t.Errorf("duplicate name %q", e.name)
		}
		names[e.name] = true
		for _, w := range append([]string{e.name}, e.keys...) {
			if w == "" || strings.ContainsRune("pox", rune(w[0])) {
				t.Errorf("%q: bad word %q", e.text, w)
			}
			for _, r := range w {
				if !emoQueryRune(r) {
					t.Errorf("%q: word %q has %q", e.text, w, r)
				}
			}
		}
	}
	if n := len(emoticons); n < 30 || n > 50 {
		t.Errorf("%d emoticons", n)
	}
}

func TestPickerTrigger(t *testing.T) {
	cases := []struct {
		typed string
		open  bool
	}{
		{":", true},
		{"hi :", true},
		{"hi :wi", true},
		{"15:", false},
		{"meshirc:", false},
		{"http:", false},
		{"/join :", false},
		{"/me :", false},
		{"::", false},
		{":-", false},
		{":)", false},
		{":(", false},
		{":D", false},
		{":P", false},
		{":p", false},
		{":wi ", false},
		{":zzzz", false},
	}
	for _, c := range cases {
		m, _ := newTestModel(t)
		typeKeys(m, c.typed)
		if _, ok := m.pickerQuery(); ok != c.open || m.layout().pop.ok != c.open {
			t.Errorf("%q: open %v, want %v", c.typed, ok, c.open)
		}
		if got := m.input.Value(); got != c.typed {
			t.Errorf("%q: input changed to %q", c.typed, got)
		}
	}
	// a paste or a multi-rune key that ends a word with ':' query
	m, _ := newTestModel(t)
	typeText(m, "ok :wi")
	if q, ok := m.pickerQuery(); !ok || q != "wi" {
		t.Fatalf("typed chunk: %q %v", q, ok)
	}
	m, _ = newTestModel(t)
	send(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(":wi"), Paste: true})
	if m.emo.open {
		t.Fatal("paste opened the picker")
	}
	// backspacing over the ':' closes it; typing letters later does not reopen
	m, _ = newTestModel(t)
	typeKeys(m, ":")
	send(m, key(tea.KeyBackspace))
	typeKeys(m, "wi")
	if m.emo.open {
		t.Fatal("open after backspace")
	}
}

func TestPickerFilter(t *testing.T) {
	m, _ := newTestModel(t)
	typeKeys(m, ":")
	if n := len(m.layout().pop.cands); n != len(emoticons) {
		t.Fatalf("empty query: %d candidates", n)
	}
	typeKeys(m, "wi")
	c := m.layout().pop.cands
	if len(c) == 0 || c[0].text != ";-)" || c[0].name != "wink" {
		t.Fatalf(":wi -> %v", c)
	}
	// names before keywords
	got := emoMatches("hap")
	if len(got) == 0 || got[0].name != "smile" {
		t.Fatalf("hap -> %v", got)
	}
	for _, e := range emoMatches("cool") {
		if e.name != "cool" && e.name != "shades" {
			t.Fatalf("cool -> %v", e)
		}
	}
	if emoMatches("cool")[0].name != "cool" {
		t.Fatal("name match not first")
	}
}

func TestPickerCloseKeepsText(t *testing.T) {
	for _, s := range []string{":)", ":(", ":-)", ":D", ":P", ":wi "} {
		m, _ := newTestModel(t)
		typeKeys(m, s)
		if m.emo.open || m.input.Value() != s {
			t.Errorf("%q: open %v value %q", s, m.emo.open, m.input.Value())
		}
	}
	m, fb := setupDemo(t, 0)
	m.focusName("#demo")
	typeKeys(m, "hey :sm")
	send(m, key(tea.KeyEsc))
	if m.emo.open || m.input.Value() != "hey :sm" {
		t.Fatalf("esc: open %v value %q", m.emo.open, m.input.Value())
	}
	// Enter now sends the text as typed
	n := len(fb.Calls)
	send(m, key(tea.KeyEnter))
	if len(fb.Calls) == n {
		t.Fatal("enter after esc did not send")
	}
}

func TestPickerInsert(t *testing.T) {
	m, fb := setupDemo(t, 0)
	m.focusName("#demo")
	typeKeys(m, "hi :wi")
	n := len(fb.Calls)
	send(m, key(tea.KeyEnter))
	if len(fb.Calls) != n {
		t.Fatalf("enter sent: %v", fb.Calls[n:])
	}
	if got := m.input.Value(); got != "hi ;-) " || m.emo.open {
		t.Fatalf("enter inserted %q (open %v)", got, m.emo.open)
	}
	typeKeys(m, "x :gri")
	send(m, key(tea.KeyTab))
	if got := m.input.Value(); got != "hi ;-) x :-D " {
		t.Fatalf("tab inserted %q", got)
	}
	// in the middle of the line: no double space, cursor after the smiley
	m.input.SetValue("a  b")
	m.input.SetCursor(2)
	typeKeys(m, ":he")
	send(m, key(tea.KeyTab))
	if got := m.input.Value(); got != "a <3 b" || m.input.Position() != 4 {
		t.Fatalf("mid-line: %q at %d", got, m.input.Position())
	}
	// a second Enter sends
	send(m, key(tea.KeyEnter))
	if len(fb.Calls) == n {
		t.Fatal("second enter did not send")
	}
}

func TestPickerNavigation(t *testing.T) {
	m, _ := setupDemo(t, 0)
	cur := m.cur
	typeKeys(m, ":")
	all := len(emoticons)
	send(m, key(tea.KeyDown))
	send(m, key(tea.KeyCtrlN))
	if m.emo.sel != 2 || m.cur != cur {
		t.Fatalf("sel %d cur %d", m.emo.sel, m.cur)
	}
	send(m, key(tea.KeyUp))
	if m.emo.sel != 1 {
		t.Fatalf("up: sel %d", m.emo.sel)
	}
	send(m, key(tea.KeyCtrlP))
	send(m, key(tea.KeyCtrlP))
	if m.emo.sel != all-1 || m.cur != cur {
		t.Fatalf("wrap: sel %d cur %d", m.emo.sel, m.cur)
	}
	// the selection stays visible and is what gets drawn highlighted
	p := m.layout().pop
	if m.emo.sel < p.off || m.emo.sel >= p.off+p.rows {
		t.Fatalf("sel %d not in [%d,%d)", m.emo.sel, p.off, p.off+p.rows)
	}
	send(m, key(tea.KeyTab))
	if got := m.input.Value(); got != emoticons[all-1].text+" " {
		t.Fatalf("inserted %q", got)
	}
	// closed: Ctrl+N and Up are theirs again
	send(m, key(tea.KeyCtrlN))
	if m.cur == cur {
		t.Fatal("ctrl+n did not switch buffers after close")
	}
}

func TestPickerMouse(t *testing.T) {
	m, _ := setupDemo(t, 40)
	typeKeys(m, "hey :")
	l := m.layout()
	p := l.pop
	if !p.ok || p.rows != pickerMaxRows || p.y+p.h != l.mainY+l.mainH || p.x < l.tlX || p.x+p.w > l.w {
		t.Fatalf("popup %+v in layout %+v", p, l)
	}
	// it is drawn where the layout says
	rows := plainRows(m)
	if r := []rune(rows[p.y+1]); !strings.Contains(string(r[p.x:p.x+p.w]), emoticons[0].text) {
		t.Fatalf("first item not at row %d: %q", p.y+1, rows[p.y+1])
	}
	// wheel scrolls the list
	send(m, wheel(p.x+2, p.y+2, false))
	send(m, wheel(p.x+2, p.y+2, false))
	if got := m.layout().pop.off; got != 2 {
		t.Fatalf("off %d after 2 notches", got)
	}
	rows = plainRows(m)
	if r := []rune(rows[p.y+1]); !strings.Contains(string(r[p.x:p.x+p.w]), emoticons[2].name) {
		t.Fatalf("scrolled row: %q", rows[p.y+1])
	}
	// a wheel over the popup does not scroll the timeline
	if m.current().scroll != 0 {
		t.Fatal("timeline scrolled")
	}
	// click on the 3rd visible item
	send(m, click(p.x+3, p.y+3))
	if got := m.input.Value(); got != "hey "+emoticons[4].text+" " || m.emo.open {
		t.Fatalf("click inserted %q (open %v)", got, m.emo.open)
	}
	if m.layout().pop.ok {
		t.Fatal("popup still in layout")
	}
}

func TestPickerView(t *testing.T) {
	m, fb := setupDemo(t, 40)
	manyChannels(t, m, fb, 25)
	m.focusName("#demo")
	sizes := [][2]int{{1, 1}, {2, 1}, {1, 2}, {5, 2}, {10, 3}, {12, 4}, {8, 5}, {20, 6}, {39, 4}, {40, 5}, {41, 6},
		{45, 3}, {60, 8}, {80, 24}, {100, 30}, {300, 80}, {20, 100}, {30, 12}}
	for _, q := range []string{"", "s", "tab", "wi"} {
		for _, sz := range sizes {
			send(m, tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
			m.input.SetValue("")
			m.closePicker()
			typeKeys(m, "look "+strings.Repeat("x", sz[0])+" :"+q)
			if !m.emo.open {
				t.Fatalf("%v %q: not open", sz, q)
			}
			checkView(t, m, sz[0], sz[1])
			if p := m.layout().pop; p.ok && (p.x < 0 || p.x+p.w > sz[0] || p.y < 0 || p.y+p.h > sz[1]-1) {
				t.Errorf("%v %q: popup %+v off screen", sz, q, p)
			}
			send(m, key(tea.KeyCtrlP))
			checkView(t, m, sz[0], sz[1])
		}
	}
}

// TestPickerSnapshot logs the demo 100x30 with the popup open
// (go test -v -run PickerSnapshot).
func TestPickerSnapshot(t *testing.T) {
	m, _ := setupDemo(t, 40)
	send(m, alt('2'))
	typeKeys(m, "nice one :")
	send(m, key(tea.KeyDown))
	rows := plainRows(m)
	t.Logf("\n%s", strings.Join(rows, "\n"))
	p := m.layout().pop
	if !strings.Contains(rows[p.y], "┌") || !strings.Contains(rows[p.y+p.h-1], fmt.Sprintf("/%d", len(emoticons))) {
		t.Fatalf("frame:\n%s", strings.Join(rows, "\n"))
	}
}
