package tui

import (
	"context"
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/thegriglat/meshirc/internal/model"
)

// bufPopupTitles is what the shown buffer popup lists (nil: not shown).
func bufPopupTitles(m *Model) []string {
	l := m.layout()
	if !l.buf.ok {
		return nil
	}
	var out []string
	for _, i := range l.buf.items {
		out = append(out, m.buffers[i].title)
	}
	return out
}

func bufTitles(m *Model, items []int) []string {
	var out []string
	for _, i := range items {
		out = append(out, m.buffers[i].title)
	}
	return out
}

// setupBufs: status #demo #random #xa #ax #c00 #c01 #c02.
func setupBufs(t *testing.T) (*Model, *FakeBackend) {
	m, fb := setupDemo(t, 0)
	for _, ch := range []string{"#xa", "#ax"} {
		if err := fb.Join(context.Background(), ch, ""); err != nil {
			t.Fatal(err)
		}
	}
	manyChannels(t, m, fb, 3)
	m.focus(0)
	return m, fb
}

func TestBufMatches(t *testing.T) {
	m, _ := setupBufs(t)
	all := bufTitles(m, m.bufMatches(""))
	if want := []string{"status", "#demo", "#random", "#xa", "#ax", "#c00", "#c01", "#c02"}; !reflect.DeepEqual(all, want) {
		t.Fatalf("all: %v, want %v", all, want)
	}
	for q, want := range map[string][]string{
		"a":       {"#ax", "status", "#random", "#xa"}, // prefix first, then sidebar order
		"A":       {"#ax", "status", "#random", "#xa"},
		"#a":      {"#ax", "status", "#random", "#xa"},
		"c0":      {"#c00", "#c01", "#c02"},
		"c01":     {"#c01"},
		"#xa":     {"#xa"},
		"x":       {"#xa", "#ax"},
		"3":       {"#random"},       // buffer 3
		"2":       {"#demo", "#c02"}, // buffer 2 first, then titles
		"st":      {"status"},
		"nothing": nil,
	} {
		if got := bufTitles(m, m.bufMatches(q)); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %v, want %v", q, got, want)
		}
	}
}

func TestBufPopupEnter(t *testing.T) {
	m, fb := setupBufs(t)
	fb.Inject(model.Message{Buffer: "#random", Author: FakeBobID, Nick: "bob", Text: "hi"})
	pump(m, fb)
	if m.buffers[2].unread == 0 {
		t.Fatal("no unread in #random")
	}
	typeKeys(m, "/b ran")
	if got := bufPopupTitles(m); !reflect.DeepEqual(got, []string{"#random"}) {
		t.Fatalf("popup %v", got)
	}
	if m.layout().cmd.hint != "" {
		t.Fatal("syntax hint shown with the buffer popup")
	}
	if rows := strings.Join(plainRows(m), "\n"); !strings.Contains(rows, " 3 #random  1 ") {
		t.Fatalf("row with number and badge:\n%s", rows)
	}
	send(m, key(tea.KeyEnter))
	if m.current().name != "#random" || m.current().unread != 0 || m.input.Value() != "" || m.layout().buf.ok {
		t.Fatalf("enter: at %q unread %d input %q", m.current().name, m.current().unread, m.input.Value())
	}
	// Down/Tab/Up select
	typeKeys(m, "/buffer a")
	send(m, key(tea.KeyDown))
	send(m, key(tea.KeyTab))
	send(m, key(tea.KeyTab))
	send(m, key(tea.KeyUp))
	send(m, key(tea.KeyEnter)) // #ax status #random #xa: the 3rd
	if m.current().name != "#random" {
		t.Fatalf("select: at %q", m.current().name)
	}
	send(m, key(tea.KeyUp)) // no popup: history
	if v := m.input.Value(); v != "/buffer 3" {
		t.Fatalf("history %q", v)
	}
	m.input.SetValue("")
	// no match: the old error
	typeKeys(m, "/buffer zzz")
	if m.layout().buf.ok {
		t.Fatal("popup without matches")
	}
	send(m, key(tea.KeyEnter))
	if !strings.Contains(bufText(m, m.current()), "no buffer zzz") {
		t.Fatal("no error for zzz")
	}
}

func TestBufPopupEsc(t *testing.T) {
	m, _ := setupBufs(t)
	typeKeys(m, "/buffer c")
	if !m.layout().buf.ok {
		t.Fatal("not shown")
	}
	send(m, key(tea.KeyEsc))
	if m.layout().buf.ok || m.input.Value() != "/buffer c" {
		t.Fatalf("esc: input %q", m.input.Value())
	}
	if m.layout().cmd.hint == "" {
		t.Fatal("no syntax hint after esc")
	}
	send(m, key(tea.KeyEnter)) // as before: /buffer c is ambiguous
	if m.cur != 0 || !strings.Contains(bufText(m, m.current()), "ambiguous") {
		t.Fatalf("enter after esc: at %q", m.current().name)
	}
	typeKeys(m, "/buffer c")
	typeKeys(m, "0")
	if got := bufPopupTitles(m); len(got) != 3 {
		t.Fatalf("reopened: %v", got)
	}
}

func TestBufPopupHotkey(t *testing.T) {
	m, _ := setupBufs(t)
	m.focus(3)
	typeKeys(m, "draft")
	send(m, key(bufHotkey))
	if v := m.input.Value(); v != "/buffer " {
		t.Fatalf("hotkey: %q", v)
	}
	l := m.layout()
	if len(bufPopupTitles(m)) != len(m.buffers) || l.cmd.ok || l.cmd.hint != "" {
		t.Fatalf("popup %v cmd %+v", bufPopupTitles(m), l.cmd)
	}
	if x := l.tlX + len(m.input.Prompt) + len("/buffer "); l.buf.x != min(x, l.w-l.buf.w) {
		t.Fatalf("x %d, want under the text at %d", l.buf.x, x)
	}
	typeKeys(m, "c02")
	send(m, key(tea.KeyEnter))
	if m.current().name != "#c02" {
		t.Fatalf("at %q", m.current().name)
	}
}

func TestBufPopupFromCmdPopup(t *testing.T) {
	m, _ := setupBufs(t)
	typeKeys(m, "/b")
	if !m.layout().cmd.ok || m.layout().buf.ok {
		t.Fatal("command list not shown for /b")
	}
	send(m, key(tea.KeyEnter)) // /buffer is first for /b: inserted
	if m.input.Value() != "/buffer " || m.layout().cmd.ok || !m.layout().buf.ok {
		t.Fatalf("after enter: %q cmd %v buf %v", m.input.Value(), m.layout().cmd.ok, m.layout().buf.ok)
	}
}

func TestBufPopupMouse(t *testing.T) {
	m, fb := setupDemo(t, 0)
	manyChannels(t, m, fb, 25)
	m.focus(0)
	send(m, key(bufHotkey))
	p := m.layout().buf
	if !p.ok || p.rows != pickerMaxRows || p.y+p.h != m.layout().mainY+m.layout().mainH {
		t.Fatalf("geometry %+v", p)
	}
	send(m, wheel(p.x+2, p.y+2, false))
	if m.layout().buf.off != 1 || m.current().scroll != 0 {
		t.Fatalf("wheel: off %d", m.layout().buf.off)
	}
	side := m.sideOff
	send(m, click(p.x+3, p.y+2)) // 2nd visible row: buffer index 2
	if m.cur != 2 || m.input.Value() != "" || m.sideOff != side {
		t.Fatalf("click: cur %d input %q", m.cur, m.input.Value())
	}
	// a far buffer: the sidebar reveals it
	send(m, key(bufHotkey))
	typeKeys(m, "c24")
	send(m, key(tea.KeyEnter))
	l := m.layout()
	if m.current().name != "#c24" || m.cur < l.sideOff || m.cur >= l.sideOff+l.sideH {
		t.Fatalf("reveal: at %q sideOff %d", m.current().name, l.sideOff)
	}
}

func TestBufPopupView(t *testing.T) {
	m, fb := setupDemo(t, 40)
	manyChannels(t, m, fb, 25)
	sizes := [][2]int{{1, 1}, {2, 1}, {5, 2}, {10, 3}, {12, 4}, {20, 6}, {39, 4}, {40, 5},
		{45, 3}, {60, 8}, {80, 24}, {100, 30}, {300, 80}, {20, 100}, {30, 12}}
	for _, in := range []string{"", "c", "c1", "zzz"} {
		for _, sz := range sizes {
			send(m, tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
			send(m, key(bufHotkey))
			typeKeys(m, in)
			checkView(t, m, sz[0], sz[1])
			if p := m.layout().buf; p.ok && (p.x < 0 || p.x+p.w > sz[0] || p.y < 0 || p.y+p.h > sz[1]-1) {
				t.Errorf("%v %q: popup %+v off screen", sz, in, p)
			}
			send(m, key(tea.KeyUp))
			checkView(t, m, sz[0], sz[1])
		}
	}
}
