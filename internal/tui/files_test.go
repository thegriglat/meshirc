package tui

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/thegriglat/meshirc/internal/chat"
	"github.com/thegriglat/meshirc/internal/model"
)

// fileTree creates files (name -> content; a name ending in "/" is a
// directory) under a new temp dir and returns it.
func fileTree(t *testing.T, files ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, f := range files {
		p := filepath.Join(dir, f)
		if strings.HasSuffix(f, "/") {
			if err := os.MkdirAll(p, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("hello"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func withHome(t *testing.T, h string) {
	old := homeDir
	homeDir = func() (string, error) { return h, nil }
	t.Cleanup(func() { homeDir = old })
}

// stubOpen replaces the system opener and returns the opened paths.
func stubOpen(t *testing.T, err error) func() []string {
	var mu sync.Mutex
	var opened []string
	old := openPath
	openPath = func(p string) error {
		mu.Lock()
		defer mu.Unlock()
		opened = append(opened, p)
		return err
	}
	t.Cleanup(func() { openPath = old })
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), opened...)
	}
}

func TestDroppedFiles(t *testing.T) {
	dir := fileTree(t, "a.txt", "my file.pdf", "it's (1).txt", "sub/")
	withHome(t, dir)
	a := filepath.Join(dir, "a.txt")
	my := filepath.Join(dir, "my file.pdf")
	odd := filepath.Join(dir, "it's (1).txt")
	tests := []struct {
		in   string
		want []string
	}{
		{a, []string{a}},
		{"  " + a + "\n", []string{a}},
		{"'" + my + "'", []string{my}},                    // iTerm, GNOME
		{`"` + my + `"`, []string{my}},                    // Windows Terminal style
		{strings.ReplaceAll(my, " ", `\ `), []string{my}}, // macOS Terminal
		{my, []string{my}},                                // unquoted, whole line
		{odd, []string{odd}},                              // a quote inside, unquoted
		{strings.NewReplacer(" ", `\ `, "'", `\'`, "(", `\(`, ")", `\)`).Replace(odd), []string{odd}},
		{"file://" + filepath.ToSlash(dir) + "/my%20file.pdf", []string{my}},
		{"file://localhost" + filepath.ToSlash(a), []string{a}},
		{a + " '" + my + "'", []string{a, my}},         // several
		{"'" + my + "'\n" + a + "\n", []string{my, a}}, // newline-separated, order kept
		{a + " " + a, []string{a}},                     // duplicates collapse
		{"~/a.txt", []string{a}},
		{"'~/my file.pdf'", []string{my}},
	}
	for _, tt := range tests {
		if got := droppedFiles(tt.in); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("droppedFiles(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
	for _, in := range []string{
		"", "   ", "hello world", "a.txt", // relative, not in cwd
		filepath.Join(dir, "nope.txt"),
		a + " " + filepath.Join(dir, "nope.txt"), // one missing: all text
		filepath.Join(dir, "sub"),                // directories are not shared
		"file://otherhost" + filepath.ToSlash(a),
		"see " + a,
	} {
		if got := droppedFiles(in); got != nil {
			t.Errorf("droppedFiles(%q) = %q, want nil (plain text)", in, got)
		}
	}
}

func TestShareArgs(t *testing.T) {
	dir := fileTree(t, "a.txt", "my file.pdf")
	a, my := filepath.Join(dir, "a.txt"), filepath.Join(dir, "my file.pdf")
	for in, want := range map[string][]string{
		"/share " + my:                  {my},
		"/share " + a + ` "` + my + `"`: {a, my},
		"/share " + strings.ReplaceAll(my, " ", `\ `) + " " + a: {my, a},
	} {
		c, err := ParseCommand(in)
		if err != nil || c.Kind != CmdShare || !reflect.DeepEqual(c.Paths, want) {
			t.Errorf("ParseCommand(%q) = %+v, %v; want paths %q", in, c, err, want)
		}
	}
}

func TestScanWordsOpenQuote(t *testing.T) {
	ws, open := scanWords(`a "b c`, true)
	if !open || len(ws) != 2 || ws[1].val != "b c" || ws[1].quote != '"' || ws[1].start != 2 {
		t.Fatalf("%+v open=%v", ws, open)
	}
	ws, open = scanWords(`a\ b `, true)
	if open || len(ws) != 1 || ws[0].val != "a b" {
		t.Fatalf("%+v open=%v", ws, open)
	}
	// no escapes: Windows paths keep their backslashes either way
	ws, _ = scanWords(`C:\Users\me\a.txt "C:\x y\b.txt"`, true)
	if ws[0].val != `C:\Users\me\a.txt` || ws[1].val != `C:\x y\b.txt` {
		t.Fatalf("%+v", ws)
	}
}

func TestPathCompletion(t *testing.T) {
	dir := fileTree(t, "report.pdf", "report-old.pdf", "my dir/inner.txt", ".hidden", "zz/")
	withHome(t, dir)
	m, _ := newTestModel(t)
	tab := func(want string) {
		t.Helper()
		send(m, key(tea.KeyTab))
		if got := m.input.Value(); got != want {
			t.Fatalf("after Tab: %q, want %q", got, want)
		}
	}
	reset := func(s string) {
		m.input.SetValue("")
		typeText(m, s)
		send(m, key(tea.KeyEsc)) // close the path popup: Tab completes as without it
	}

	reset("/share " + dir + "/my")
	tab("/share " + dir + `/my\ dir/`)
	tab("/share " + dir + `/my\ dir/inner.txt `)
	c, err := ParseCommand(m.input.Value())
	if err != nil || !reflect.DeepEqual(c.Paths, []string{filepath.Join(dir, "my dir", "inner.txt")}) {
		t.Fatalf("parse completed line: %+v %v", c, err)
	}

	reset("/share " + dir + "/re")
	tab("/share " + dir + "/report")
	tab("/share " + dir + "/report-old.pdf ")
	tab("/share " + dir + "/report.pdf ")
	tab("/share " + dir + "/report-old.pdf ")

	reset(`/share "` + dir + "/my")
	tab(`/share "` + dir + "/my dir/")
	tab(`/share "` + dir + `/my dir/inner.txt" `)

	reset("/share ~/r")
	tab("/share ~/report")

	reset("/share " + dir + "/.")
	tab("/share " + dir + "/.hidden ")

	// a second path after a first one
	reset("/share " + dir + "/report.pdf " + dir + "/z")
	tab("/share " + dir + "/report.pdf " + dir + "/zz/")

	// no match: nothing changes, and no nick completion either
	reset("/share " + dir + "/nothing")
	tab("/share " + dir + "/nothing")
}

func TestDropConfirm(t *testing.T) {
	dir := fileTree(t, "a.txt", "my file.pdf")
	a, my := filepath.Join(dir, "a.txt"), filepath.Join(dir, "my file.pdf")
	m, fb := setupDemo(t, 0)
	m.focusName("#demo")
	calls := func() string { return strings.Join(fb.Calls, "\n") }

	// typed (or dropped without bracketed paste) and Enter: a question
	enter(m, a)
	if m.ask == nil || strings.Contains(calls(), "Send") {
		t.Fatalf("no question; calls:\n%s", calls())
	}
	rows := plainRows(m)
	if last := rows[len(rows)-2]; !strings.Contains(last, "share a.txt (5 B) to #demo? Enter - yes, Esc - no") {
		t.Fatalf("prompt row %q", last)
	}
	typeText(m, "x") // ignored while asking
	send(m, key(tea.KeyEnter))
	pump(m, fb)
	if m.ask != nil || !strings.Contains(calls(), "Share #demo "+a) {
		t.Fatalf("Enter did not share; calls:\n%s", calls())
	}
	if !strings.Contains(fileLine(m.current().files[0]), "[1] a.txt  5 B  shared from") {
		t.Fatalf("file line %q", fileLine(m.current().files[0]))
	}

	// bracketed paste of two quoted paths: asks at once; Esc declines and
	// gives the text back, Enter then sends it as text
	n := len(fb.Calls)
	pasted := `'` + my + `' ` + a
	send(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(pasted), Paste: true})
	if m.ask == nil || !strings.Contains(m.ask.prompt, "2 files: my file.pdf, a.txt (10 B) to #demo") {
		t.Fatalf("paste: ask %+v", m.ask)
	}
	send(m, key(tea.KeyEsc))
	if m.ask != nil || m.input.Value() != pasted || len(fb.Calls) != n {
		t.Fatalf("Esc: input %q calls %v", m.input.Value(), fb.Calls[n:])
	}
	send(m, key(tea.KeyEnter))
	pump(m, fb)
	if m.ask != nil || !strings.Contains(calls(), "Send #demo text "+pasted) {
		t.Fatalf("Enter after Esc did not send text; calls:\n%s", calls())
	}

	// a paste into a non-empty input is just text
	typeText(m, "see ")
	send(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(a), Paste: true})
	if m.ask != nil || m.input.Value() != "see "+a {
		t.Fatalf("paste into text: %q ask=%v", m.input.Value(), m.ask)
	}
	m.input.SetValue("")

	// text that is not a path, and paths that do not exist, go out as is
	missing := "'" + filepath.Join(dir, "missing.txt") + "'"
	enter(m, missing)
	if m.ask != nil || !strings.Contains(calls(), "Send #demo text "+missing) {
		t.Fatalf("missing path not sent as text; ask=%+v", m.ask)
	}
	// "//" escapes a leading slash: sent as text without a question
	enter(m, "/"+a)
	if m.ask != nil || !strings.Contains(calls(), "Send #demo text "+a) {
		t.Fatalf("// path: ask=%+v", m.ask)
	}

	// in a DM the question is whether to send the path as text
	fb.Inject(model.Message{Buffer: model.DMBuffer(FakeBobID), Author: FakeBobID, Nick: "bob", Text: "yo"})
	pump(m, fb)
	m.focusName("@" + FakeBobID)
	enter(m, a)
	if m.ask == nil || !m.ask.asText || !strings.Contains(m.ask.prompt, "send the path of a.txt (5 B) as text?") {
		t.Fatalf("DM ask %+v", m.ask)
	}
	send(m, key(tea.KeyEnter))
	pump(m, fb)
	if !strings.Contains(calls(), "Send @"+FakeBobID+" text "+a) {
		t.Fatalf("DM text not sent:\n%s", calls())
	}
}

// fileRow returns the screen row showing text, or fails.
func fileRow(t *testing.T, m *Model, text string) int {
	t.Helper()
	for i, r := range plainRows(m) {
		if strings.Contains(r, text) {
			return i
		}
	}
	t.Fatalf("%q not on screen:\n%s", text, stripANSI(m.View()))
	return -1
}

// waitFile pumps events until file e is in state st.
func waitFile(t *testing.T, m *Model, fb *FakeBackend, e *fileEntry, st fileState) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for e.state != st {
		if time.Now().After(deadline) {
			t.Fatalf("file %d: state %d, want %d (%s)", e.num, e.state, st, fileLine(e))
		}
		time.Sleep(5 * time.Millisecond)
		pump(m, fb)
	}
}

func injectFile(fb *FakeBackend, name string, size int64) model.Message {
	return fb.Inject(model.Message{Buffer: "#demo", Author: FakeAliceID, Nick: "alice", Kind: model.KindFile,
		File: &model.FileRef{CID: fakeCID(), Name: name, Size: size}})
}

func TestFileNumbersStable(t *testing.T) {
	m, fb := setupDemo(t, 0)
	m.focusName("#demo")
	injectFile(fb, "a.pdf", 2200000)
	f2 := injectFile(fb, "b.pdf", 10)
	fb.Inject(f2) // the same message again: no new number
	pump(m, fb)
	b := m.current()
	if len(b.files) != 2 || fileLine(b.files[0]) != "[1] a.pdf  2.1 MiB  - click or /get 1" {
		t.Fatalf("files %d, line %q", len(b.files), fileLine(b.files[0]))
	}
	// an older page of history with another file: the next number, the
	// shown ones keep theirs
	old := model.Message{ID: "old-1", Buffer: "#demo", Author: FakeBobID, Nick: "bob", Kind: model.KindFile, Clock: 1,
		TS: time.Now().Add(-time.Hour), File: &model.FileRef{CID: "bafyoldoldold", Name: "old.txt", Size: 3}}
	send(m, historyMsg{buffer: "#demo", msgs: []model.Message{old}, older: true})
	if len(b.files) != 3 || b.files[2].ref.Name != "old.txt" || b.files[0].ref.Name != "a.pdf" || b.files[1].ref.Name != "b.pdf" {
		t.Fatalf("numbers moved: %v %v %v", b.files[0].ref.Name, b.files[1].ref.Name, b.files[2].ref.Name)
	}
	if b.items[0].file != b.files[2] {
		t.Fatal("old file not at the top")
	}
	// /get without a number is the newest in the timeline, not the
	// highest number
	if e, _ := b.fileByNum(0); e != b.files[1] {
		t.Fatalf("newest = %d", e.num)
	}
	// a second message with the same CID shares the entry
	again := f2
	again.ID = "again"
	fb.Inject(again)
	pump(m, fb)
	if len(b.files) != 3 {
		t.Fatalf("re-share got a new number: %d files", len(b.files))
	}
}

func TestClickFile(t *testing.T) {
	opened := stubOpen(t, nil)
	m, fb := setupDemo(t, 0)
	m.focusName("#demo")
	injectFile(fb, "report.pdf", 2200000)
	pump(m, fb)
	l := m.layout()
	y := fileRow(t, m, "[1] report.pdf")
	send(m, click(l.tlX+40, y))
	e := m.current().files[0]
	if !strings.Contains(strings.Join(fb.Calls, "\n"), "Get #demo "+e.ref.CID) {
		t.Fatalf("click did not download: %v", fb.Calls)
	}
	waitFile(t, m, fb, e, fileSaved)
	want := filepath.Join(fb.DownloadDir, "report.pdf")
	if e.path != want || !strings.Contains(fileLine(e), "saved "+want+" - click or /open 1") {
		t.Fatalf("saved line %q", fileLine(e))
	}
	if fi, err := os.Stat(want); err != nil || fi.Size() != 2200000 {
		t.Fatalf("fake file: %v", err)
	}
	if len(opened()) != 0 {
		t.Fatal("download opened the file")
	}
	// the line re-renders with the new state
	if !strings.Contains(bufText(m, m.current()), "[1] report.pdf  2.1 MiB  saved") {
		t.Fatalf("timeline:\n%s", bufText(m, m.current()))
	}
	// second click opens it
	y = fileRow(t, m, "[1] report.pdf")
	n := len(fb.Calls)
	send(m, click(l.tlX+40, y))
	if got := opened(); len(got) != 1 || got[0] != want || len(fb.Calls) != n {
		t.Fatalf("opened %v calls %v", got, fb.Calls[n:])
	}
	if !strings.Contains(notices(m.current()), "opened "+want) {
		t.Fatal("no opened notice")
	}
	// a click elsewhere in the timeline does nothing
	send(m, click(l.tlX+40, 2))
	if len(fb.Calls) != n {
		t.Fatalf("stray click: %v", fb.Calls[n:])
	}
}

func TestGetOpenFilesCommands(t *testing.T) {
	opened := stubOpen(t, nil)
	m, fb := setupDemo(t, 0)
	m.focusName("#demo")
	enter(m, "/get")
	enter(m, "/open")
	enter(m, "/files")
	txt := notices(m.current())
	if !strings.Contains(txt, "no files in this buffer yet") || !strings.Contains(txt, "no files in #demo yet") {
		t.Fatalf("empty:\n%s", txt)
	}
	injectFile(fb, "a.bin", 100)
	injectFile(fb, "b.bin", 200)
	pump(m, fb)
	b := m.current()
	a, bb := b.files[0], b.files[1]

	enter(m, "/get 7")
	if !strings.Contains(notices(b), "no file 7 here (/files lists them)") {
		t.Fatal("/get 7")
	}
	enter(m, "/get") // newest: b.bin
	if bb.state != fileDownloading || a.state != fileRemote {
		t.Fatalf("/get: states %d %d", a.state, bb.state)
	}
	enter(m, "/get 2")
	if !strings.Contains(notices(b), "b.bin is already downloading") {
		t.Fatal("second /get while downloading")
	}
	waitFile(t, m, fb, bb, fileSaved)
	enter(m, "/get 2")
	if !strings.Contains(notices(b), "b.bin is already at "+bb.path+" (/open 2)") {
		t.Fatalf("/get of a saved file:\n%s", notices(b))
	}
	// /get N dir downloads again into dir
	other := t.TempDir()
	enter(m, "/get 2 "+other)
	waitFile(t, m, fb, bb, fileSaved)
	if bb.path != filepath.Join(other, "b.bin") {
		t.Fatalf("path %q", bb.path)
	}

	// /open of a file not downloaded yet: download, then open
	enter(m, "/open 1")
	if a.state != fileDownloading || !a.openWhen || !strings.Contains(fileLine(a), "downloading 0%, opens when done") {
		t.Fatalf("/open 1: %q", fileLine(a))
	}
	waitFile(t, m, fb, a, fileSaved)
	if got := opened(); len(got) != 1 || got[0] != a.path {
		t.Fatalf("opened %v", got)
	}
	// /open of a saved file whose copy is gone downloads it again
	if err := os.Remove(a.path); err != nil {
		t.Fatal(err)
	}
	enter(m, "/open 1")
	if !strings.Contains(notices(b), "a.bin is gone, downloading again") {
		t.Fatal("gone")
	}
	waitFile(t, m, fb, a, fileSaved)
	if got := opened(); len(got) != 2 {
		t.Fatalf("opened %v", got)
	}

	enter(m, "/files")
	txt = notices(b)
	for _, want := range []string{
		"files in #demo:",
		"[1] a.bin  100 B  from alice·a11c  " + shortDate(time.Now()) + "  saved " + a.path,
		"[2] b.bin  200 B  from alice·a11c  " + shortDate(time.Now()) + "  saved " + bb.path,
	} {
		if !strings.Contains(txt, want) {
			t.Fatalf("/files: no %q in\n%s", want, txt)
		}
	}

	// /get <cid prefix> still works and updates the numbered entry
	n := len(fb.Calls)
	enter(m, "/get "+a.ref.CID[:14])
	if !strings.Contains(strings.Join(fb.Calls[n:], "\n"), "Get #demo "+a.ref.CID) || a.state != fileDownloading {
		t.Fatalf("/get prefix: %v", fb.Calls[n:])
	}
	waitFile(t, m, fb, a, fileSaved)
}

func TestOpenError(t *testing.T) {
	stubOpen(t, errors.New("no handler"))
	m, fb := setupDemo(t, 0)
	m.focusName("#demo")
	injectFile(fb, "a.bin", 1)
	pump(m, fb)
	e := m.current().files[0]
	enter(m, "/open")
	waitFile(t, m, fb, e, fileSaved)
	deadline := time.Now().Add(time.Second)
	for !strings.Contains(notices(m.current()), "open "+e.path+": no handler") {
		if time.Now().After(deadline) {
			t.Fatalf("no open error:\n%s", notices(m.current()))
		}
		time.Sleep(5 * time.Millisecond)
		pump(m, fb)
	}
}

func TestFileStateEvents(t *testing.T) {
	m, fb := setupDemo(t, 0)
	m.focusName("#demo")
	f := injectFile(fb, "x.iso", 1000)
	pump(m, fb)
	b := m.current()
	e := b.files[0]
	lines := len(b.items)
	ev := func(typ chat.EventType, x chat.Transfer, text string) {
		x.CID, x.Name, x.Total = f.File.CID, "x.iso", 1000
		send(m, eventMsg{chat.Event{Type: typ, Buffer: "#demo", Text: text, Xfer: &x}})
	}
	ev(chat.EvTransfer, chat.Transfer{ID: 7, State: chat.XferActive, Done: 420}, "downloading x.iso: 42%")
	if e.state != fileDownloading || !strings.Contains(bufText(m, b), "[1] x.iso  1000 B  downloading 42%") {
		t.Fatalf("progress:\n%s", bufText(m, b))
	}
	if len(b.items) != lines {
		t.Fatal("progress added a line")
	}
	ev(chat.EvError, chat.Transfer{ID: 7, State: chat.XferFailed, Err: "stalled"}, "download of x.iso failed: stalled")
	if e.state != fileFailed || fileLine(e) != "[1] x.iso  1000 B  failed: stalled - click or /get 1 to retry" ||
		!strings.Contains(bufText(m, b), "!! │ download of x.iso failed: stalled") {
		t.Fatalf("failed:\n%s", bufText(m, b))
	}
	ev(chat.EvTransfer, chat.Transfer{ID: 8, State: chat.XferDone, Done: 1000, Path: "/dl/x.iso"}, "saved /dl/x.iso (1000 B)")
	if e.state != fileSaved || e.path != "/dl/x.iso" || !strings.Contains(bufText(m, b), "<> │ saved /dl/x.iso (1000 B)") {
		t.Fatalf("done:\n%s", bufText(m, b))
	}

	// uploads: one line per transfer, rewritten in place
	lines = len(b.items)
	up := func(x chat.Transfer, text string) {
		x.ID, x.Upload, x.Name = 9, true, "big.bin"
		send(m, eventMsg{chat.Event{Type: chat.EvTransfer, Buffer: "#demo", Text: text, Xfer: &x}})
	}
	up(chat.Transfer{State: chat.XferActive}, "sharing big.bin (1 MiB)…")
	up(chat.Transfer{State: chat.XferActive, Done: 1 << 19, Total: 1 << 20}, "uploading big.bin: 50%")
	if len(b.items) != lines+1 || b.items[len(b.items)-1].text != "uploading big.bin: 50%" {
		t.Fatalf("upload lines:\n%s", bufText(m, b))
	}
	up(chat.Transfer{State: chat.XferDone, CID: "bafyup", Path: "/src/big.bin"}, "shared big.bin (1 MiB) bafyup")
	if len(b.items) != lines+1 || b.items[len(b.items)-1].text != "shared big.bin (1 MiB) bafyup" {
		t.Fatalf("upload done:\n%s", bufText(m, b))
	}
	// the own file message arriving after the upload event is local
	fb.Inject(model.Message{Buffer: "#demo", Author: FakeSelfID, Nick: "me", Mine: true, Kind: model.KindFile,
		File: &model.FileRef{CID: "bafyup", Name: "big.bin", Size: 1 << 20}})
	pump(m, fb)
	if own := b.fileByCID["bafyup"]; own == nil || own.state != fileLocal || own.path != "/src/big.bin" {
		t.Fatalf("own file %+v", own)
	}

	// a Get that fails at once marks the file failed
	ghost := model.Message{ID: "ghost", Buffer: "#demo", Author: FakeBobID, Nick: "bob", Kind: model.KindFile, Clock: 1000,
		TS: time.Now(), File: &model.FileRef{CID: "bafyghost", Name: "ghost.txt", Size: 1}}
	send(m, historyMsg{buffer: "#demo", msgs: []model.Message{ghost}})
	g := b.fileByCID["bafyghost"]
	enter(m, "/get "+strconv.Itoa(g.num))
	if g.state != fileFailed || !strings.Contains(fileLine(g), "failed: no file") {
		t.Fatalf("ghost: %q", fileLine(g))
	}
}

// notices joins the texts of the non-message lines of b (unwrapped).
func notices(b *buffer) string {
	var sb strings.Builder
	for _, it := range b.items {
		if it.fileBuf != nil { // a /files row: as it shows now
			sb.WriteString(it.fileRowText())
			sb.WriteByte('\n')
		} else if it.kind != itemMsg {
			sb.WriteString(it.text)
			sb.WriteByte('\n')
		}
	}
	return sb.String()
}
