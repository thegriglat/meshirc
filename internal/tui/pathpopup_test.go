package tui

import (
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func itemNames(items []pathItem) []string {
	var out []string
	for _, it := range items {
		n := it.name
		if it.dir {
			n += "/"
		}
		out = append(out, n)
	}
	return out
}

// popupNames is what the shown path popup lists (nil: not shown).
func popupNames(m *Model) []string {
	l := m.layout()
	if !l.path.ok {
		return nil
	}
	return itemNames(l.path.items)
}

func TestPathMatches(t *testing.T) {
	dir := fileTree(t, "Report.pdf", "old-report.txt", "reports/", "notes.txt", ".report", "zz/")
	got := itemNames(pathMatches(dir + "/rep"))
	want := []string{"reports/", "Report.pdf", "old-report.txt"} // prefix first, dirs first
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("rep: %v, want %v", got, want)
	}
	if got := itemNames(pathMatches(dir + "/")); !reflect.DeepEqual(got,
		[]string{"reports/", "zz/", "notes.txt", "old-report.txt", "Report.pdf"}) {
		t.Fatalf("all: %v", got)
	}
	if got := itemNames(pathMatches(dir + "/.r")); !reflect.DeepEqual(got, []string{".report"}) {
		t.Fatalf("hidden: %v", got)
	}
	if got := pathMatches(dir + "/nothing"); len(got) != 0 {
		t.Fatalf("nothing: %v", itemNames(got))
	}
	it := pathMatches(dir + "/PORT")[0]
	if it.name[it.at:it.at+it.n] != "port" {
		t.Fatalf("match mark %+v", it)
	}
	// the empty word lists the current directory
	t.Chdir(dir)
	if got := itemNames(pathMatches("")); len(got) != 5 {
		t.Fatalf("cwd: %v", got)
	}
}

func TestPathPopupInsert(t *testing.T) {
	dir := fileTree(t, "my dir/inner.txt", "my dir/other.txt", "notes.txt")
	m, _ := newTestModel(t)
	typeText(m, "/share "+dir+"/my")
	if got := popupNames(m); !reflect.DeepEqual(got, []string{"my dir/"}) {
		t.Fatalf("popup %v", got)
	}
	if m.layout().cmd.hint != "" {
		t.Fatal("syntax hint shown with the path popup")
	}
	send(m, key(tea.KeyTab)) // into the directory: escaped, popup lists it
	if got, want := m.input.Value(), "/share "+dir+`/my\ dir/`; got != want {
		t.Fatalf("after Tab %q, want %q", got, want)
	}
	if got := popupNames(m); !reflect.DeepEqual(got, []string{"inner.txt", "other.txt"}) {
		t.Fatalf("popup in dir %v", got)
	}
	send(m, key(tea.KeyDown))
	send(m, key(tea.KeyTab))
	if got, want := m.input.Value(), "/share "+dir+`/my\ dir/other.txt `; got != want {
		t.Fatalf("after file %q, want %q", got, want)
	}
	if popupNames(m) != nil {
		t.Fatal("popup still open after a file")
	}
	c, err := ParseCommand(m.input.Value())
	if err != nil || !reflect.DeepEqual(c.Paths, []string{filepath.Join(dir, "my dir", "other.txt")}) {
		t.Fatalf("parse %+v %v", c, err)
	}

	// inside an opened quote the quote is kept and closed on a file
	m.input.SetValue("")
	typeText(m, `/share "`+dir+"/my dir/inn")
	send(m, key(tea.KeyEnter))
	if got, want := m.input.Value(), `/share "`+dir+`/my dir/inner.txt" `; got != want {
		t.Fatalf("quoted %q, want %q", got, want)
	}
}

func TestPathPopupEsc(t *testing.T) {
	dir := fileTree(t, "a.txt", "b.txt")
	m, _ := newTestModel(t)
	typeText(m, "/share "+dir+"/")
	if len(popupNames(m)) != 2 {
		t.Fatalf("popup %v", popupNames(m))
	}
	send(m, key(tea.KeyEsc))
	if popupNames(m) != nil {
		t.Fatal("Esc did not close")
	}
	if m.layout().cmd.hint == "" {
		t.Fatal("syntax hint not back after Esc")
	}
	typeText(m, "b")
	if got := popupNames(m); !reflect.DeepEqual(got, []string{"b.txt"}) {
		t.Fatalf("after typing %v", got)
	}
	// no candidates: no popup
	typeText(m, "zzz")
	if popupNames(m) != nil {
		t.Fatal("popup without candidates")
	}
	// not a path command, or the cursor not in the last word
	m.input.SetValue("")
	typeText(m, "/me "+dir+"/")
	if popupNames(m) != nil {
		t.Fatal("popup for /me")
	}
	m.input.SetValue("")
	typeText(m, "/share "+dir+"/a.txt "+dir+"/")
	m.input.SetCursor(len("/share ") + 2)
	m.pathSync()
	if popupNames(m) != nil {
		t.Fatal("popup with the cursor before the last word")
	}
}

func TestPathPopupEnterDoesNotSend(t *testing.T) {
	dir := fileTree(t, "a.txt", "sub/x.txt")
	m, fb := setupDemo(t, 0)
	m.focusName("#demo")
	calls := func() string { return strings.Join(fb.Calls, "\n") }
	typeText(m, "/share "+dir+"/a")
	send(m, key(tea.KeyEnter))
	if got := m.input.Value(); got != "/share "+dir+"/a.txt " || strings.Contains(calls(), "Share") {
		t.Fatalf("first Enter: %q; calls:\n%s", got, calls())
	}
	send(m, key(tea.KeyEnter))
	pump(m, fb)
	if !strings.Contains(calls(), "Share #demo "+dir+"/a.txt") {
		t.Fatalf("second Enter did not share; calls:\n%s", calls())
	}
	// a file name typed in full: Enter sends right away
	typeText(m, "/share "+dir+"/sub/x.txt")
	if popupNames(m) == nil {
		t.Fatal("no popup for the full name")
	}
	send(m, key(tea.KeyEnter))
	pump(m, fb)
	if m.input.Value() != "" || !strings.Contains(calls(), "Share #demo "+dir+"/sub/x.txt") {
		t.Fatalf("full name not sent: %q; calls:\n%s", m.input.Value(), calls())
	}
}

func TestPathPopupOpen(t *testing.T) {
	dir := fileTree(t, "a1.txt", "b.txt")
	m, _ := newTestModel(t)
	opened := stubOpen(t, nil)
	typeText(m, "/open 1")
	if popupNames(m) != nil {
		t.Fatal("popup for /open N")
	}
	m.input.SetValue("")
	typeText(m, "/open "+dir+"/b")
	if got := popupNames(m); !reflect.DeepEqual(got, []string{"b.txt"}) {
		t.Fatalf("popup %v", got)
	}
	send(m, key(tea.KeyEnter))
	if got := m.input.Value(); got != "/open "+dir+"/b.txt" {
		t.Fatalf("inserted %q", got)
	}
	send(m, key(tea.KeyEnter))
	if got := opened(); !reflect.DeepEqual(got, []string{dir + "/b.txt"}) {
		t.Fatalf("opened %v", got)
	}
	if _, err := ParseCommand("/open " + dir + "/missing"); err == nil {
		t.Fatal("missing path accepted")
	}
}

func TestPathPopupMouse(t *testing.T) {
	var files []string
	for i := 0; i < 12; i++ {
		files = append(files, fmt.Sprintf("f%02d.txt", i))
	}
	dir := fileTree(t, files...)
	m, _ := newTestModel(t)
	typeText(m, "/share "+dir+"/")
	p := m.layout().path
	if !p.ok || p.rows != pickerMaxRows || len(p.items) != 12 {
		t.Fatalf("box %+v", p.popBox)
	}
	send(m, wheel(p.x+1, p.y+1, false))
	if p := m.layout().path; p.off != 1 {
		t.Fatalf("wheel off %d", p.off)
	}
	p = m.layout().path
	send(m, click(p.x+2, p.y+1+2)) // third visible row: f03
	if got := m.input.Value(); got != "/share "+dir+"/f03.txt " {
		t.Fatalf("click inserted %q", got)
	}
	if m.layout().path.ok {
		t.Fatal("popup open after a click on a file")
	}
}

func TestPathPopupView(t *testing.T) {
	dir := fileTree(t, "a-rather-long-file-name-that-will-not-fit-into-a-small-terminal.txt", "sub/", "b.txt")
	m, _ := newTestModel(t)
	typeText(m, "/share "+dir+"/")
	for _, sz := range [][2]int{{100, 30}, {60, 12}, {30, 8}, {12, 5}, {8, 3}, {3, 2}, {1, 1}} {
		send(m, tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		checkView(t, m, sz[0], sz[1])
	}
	send(m, tea.WindowSizeMsg{Width: 100, Height: 30})
	rows := plainRows(m)
	p := m.layout().path
	if !strings.Contains(rows[p.y+1], "sub/") || !strings.Contains(rows[p.y], "┌") {
		t.Fatalf("popup not drawn:\n%s", strings.Join(rows, "\n"))
	}
}
