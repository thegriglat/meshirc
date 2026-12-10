package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/thegriglat/meshirc/internal/model"
)

// storeFile adds a file message to the fake's history without showing it.
func storeFile(fb *FakeBackend, buf, name string, clock uint64, ts time.Time) model.Message {
	return fb.AddMessage(model.Message{Buffer: buf, Author: FakeBobID, Nick: "bob", Kind: model.KindFile,
		Clock: clock, TS: ts, File: &model.FileRef{CID: fakeCID(), Name: name, Size: 2048}})
}

// rowOf returns the /files row item of b whose text contains s.
func rowOf(t *testing.T, b *buffer, s string) *item {
	t.Helper()
	for i := len(b.items) - 1; i >= 0; i-- {
		if it := b.items[i]; it.fileBuf != nil && strings.Contains(it.fileRowText(), s) {
			return it
		}
	}
	t.Fatalf("no /files row %q in\n%s", s, notices(b))
	return nil
}

func TestFilesFromHistory(t *testing.T) {
	m, fb := setupDemo(t, historyPage+10)
	old := time.Date(2020, 3, 4, 5, 6, 0, 0, time.Local)
	o1 := storeFile(fb, "#demo", "Old-Report.pdf", 1, old)
	o2 := storeFile(fb, "#demo", "older.txt", 2, old.Add(time.Minute))
	m.focusName("#demo")
	live := injectFile(fb, "new.bin", 10)
	pump(m, fb)
	b := m.current()
	if len(b.files) != 1 || b.files[0].ref.CID != live.File.CID {
		t.Fatalf("before /files: %d files", len(b.files))
	}

	enter(m, "/files")
	if len(b.files) != 3 || b.files[0].ref.Name != "new.bin" || b.files[1].ref.Name != "Old-Report.pdf" ||
		b.files[2].ref.Name != "older.txt" {
		t.Fatalf("numbers: %+v", b.files)
	}
	txt := notices(b)
	for _, want := range []string{
		"files in #demo:",
		"[1] new.bin  10 B  from alice·a11c  " + shortDate(time.Now()) + "  not downloaded",
		"[2] Old-Report.pdf  2.0 KiB  from bob·b0b0  2020-03-04  not downloaded",
		"[3] older.txt  2.0 KiB  from bob·b0b0  2020-03-04  not downloaded",
	} {
		if !strings.Contains(txt, want) {
			t.Fatalf("no %q in\n%s", want, txt)
		}
	}
	// again: nothing renumbered, no duplicates
	enter(m, "/files")
	if len(b.files) != 3 {
		t.Fatalf("second /files: %d files", len(b.files))
	}

	// /get N works for a file the timeline has not loaded
	enter(m, "/get 2")
	e := b.files[1]
	if !strings.Contains(strings.Join(fb.Calls, "\n"), "Get #demo "+o1.File.CID) {
		t.Fatalf("/get 2: %v", fb.Calls)
	}
	waitFile(t, m, fb, e, fileSaved)
	// the row re-renders with the state
	if r := rowOf(t, b, "[2] Old-Report.pdf"); !strings.Contains(r.fileRowText(), "saved ") {
		t.Fatalf("row %q", r.fileRowText())
	}

	// loading that history later reuses the numbers
	send(m, historyMsg{buffer: "#demo", msgs: []model.Message{o1, o2}, older: true})
	if len(b.files) != 3 || b.items[0].file != b.files[1] || b.items[1].file != b.files[2] {
		t.Fatalf("history renumbered: %d files", len(b.files))
	}

	// filter: case-insensitive part of the name
	n := len(b.items)
	enter(m, "/files REPORT")
	txt = notices(&buffer{items: b.items[n:]})
	if !strings.Contains(txt, `files in #demo matching "REPORT":`) || !strings.Contains(txt, "[2] Old-Report.pdf") ||
		strings.Contains(txt, "older.txt") || strings.Contains(txt, "new.bin") {
		t.Fatalf("filter:\n%s", txt)
	}
	enter(m, "/files nothing-like-it")
	if !strings.Contains(notices(b), `no files matching "nothing-like-it" in #demo`) {
		t.Fatalf("no match:\n%s", notices(b))
	}
}

func TestFilesAll(t *testing.T) {
	m, fb := setupDemo(t, 0)
	storeFile(fb, "#random", "r1.txt", 0, time.Now())
	r2 := storeFile(fb, "#random", "Second.PDF", 0, time.Now())
	storeFile(fb, "#gone", "left-behind.zip", 0, time.Now()) // a buffer that is not open
	m.focusName("#demo")
	injectFile(fb, "d.pdf", 1)
	pump(m, fb)
	// #random has a number given already: kept
	rnd := mustBuf(t, m, "#random")

	enter(m, "/files all")
	here := m.current()
	txt := notices(here)
	for _, want := range []string{
		"files in #demo:",
		"#demo [1] d.pdf",
		"files in #random (click a line, or /get N in #random):",
		"#random [1] r1.txt",
		"#random [2] Second.PDF",
		"files in #gone (click a line, or /get N in #gone):",
		"#gone [1] left-behind.zip",
	} {
		if !strings.Contains(txt, want) {
			t.Fatalf("no %q in\n%s", want, txt)
		}
	}
	if strings.Index(txt, "files in #demo") > strings.Index(txt, "files in #random") ||
		strings.Index(txt, "files in #random") > strings.Index(txt, "files in #gone") {
		t.Fatalf("grouping order:\n%s", txt)
	}
	// the numbers live in their own buffers
	if len(rnd.files) != 2 || rnd.files[1].ref.CID != r2.File.CID || len(here.files) != 1 {
		t.Fatalf("numbers: #random %d, #demo %d", len(rnd.files), len(here.files))
	}
	if e, err := rnd.fileByNum(2); err != nil || e.ref.Name != "Second.PDF" {
		t.Fatalf("#random file 2: %v", err)
	}

	// a click on a row of another buffer downloads that buffer's file
	send(m, clickOn(m, "#random [2] Second.PDF"))
	if !strings.Contains(strings.Join(fb.Calls, "\n"), "Get #random "+r2.File.CID) {
		t.Fatalf("click: %v", fb.Calls)
	}
	waitFile(t, m, fb, rnd.files[1], fileSaved)

	// also for a buffer that is not open; the state follows the transfer
	send(m, clickOn(m, "#gone [1] left-behind.zip"))
	g := m.detached["#gone"]
	if g == nil || len(g.files) != 1 {
		t.Fatal("#gone not kept")
	}
	waitFile(t, m, fb, g.files[0], fileSaved)
	if r := rowOf(t, here, "#gone [1]"); !strings.Contains(r.fileRowText(), "saved ") {
		t.Fatalf("row %q", r.fileRowText())
	}
	// opening it later keeps the number
	if err := fb.Join(context.Background(), "#gone", ""); err != nil {
		t.Fatal(err)
	}
	pump(m, fb)
	gb := mustBuf(t, m, "#gone")
	shown := false
	for _, it := range gb.items {
		shown = shown || (it.kind == itemMsg && it.file == g.files[0])
	}
	if gb != g || !shown || len(g.files) != 1 {
		t.Fatalf("#gone reopened: same %v, shown %v", gb == g, shown)
	}
	if _, still := m.detached["#gone"]; still {
		t.Fatal("still detached")
	}

	// /files all with a filter
	n := len(here.items)
	enter(m, "/files all pdf")
	txt = notices(&buffer{items: here.items[n:]})
	if !strings.Contains(txt, "#demo [1] d.pdf") || !strings.Contains(txt, "#random [2] Second.PDF") ||
		strings.Contains(txt, "r1.txt") || strings.Contains(txt, "#gone") {
		t.Fatalf("filtered all:\n%s", txt)
	}
	// in the status buffer /files lists every buffer
	m.focus(0)
	enter(m, "/files")
	if txt := notices(m.status()); !strings.Contains(txt, "#random [1] r1.txt") {
		t.Fatalf("status /files:\n%s", txt)
	}
}

// clickOn is a left click on the screen row showing text.
func clickOn(m *Model, text string) any {
	for i, r := range plainRows(m) {
		if strings.Contains(r, text) {
			return click(m.layout().tlX+20, i)
		}
	}
	panic("not on screen: " + text)
}

func TestFilesDeleted(t *testing.T) {
	m, fb := setupDemo(t, historyPage+10)
	mine := fb.AddMessage(model.Message{Buffer: "#demo", Author: FakeSelfID, Nick: "me", Mine: true, Kind: model.KindFile,
		Clock: 1, TS: time.Now().Add(-time.Hour), File: &model.FileRef{CID: fakeCID(), Name: "oops.txt", Size: 1}})
	storeFile(fb, "#demo", "keep.txt", 2, time.Now().Add(-time.Hour))
	m.focusName("#demo")
	b := m.current()
	enter(m, "/files")
	if len(b.files) != 2 || b.files[0].ref.Name != "oops.txt" {
		t.Fatalf("files %+v", b.files)
	}
	row := rowOf(t, b, "[1] oops.txt")
	// deleted while only listed (not in the timeline): the number stays,
	// the row says so, /get and clicks refuse it
	if err := fb.Delete(context.Background(), "#demo", mine.ID); err != nil {
		t.Fatal(err)
	}
	pump(m, fb)
	if !b.files[0].deleted || row.fileRowText() != "[1] deleted by its author" {
		t.Fatalf("row %q", row.fileRowText())
	}
	n := len(fb.Calls)
	enter(m, "/get 1")
	send(m, clickOn(m, "[1] deleted by its author"))
	if len(fb.Calls) != n || !strings.Contains(notices(b), "file 1 was deleted by its author") {
		t.Fatalf("deleted file fetched: %v\n%s", fb.Calls[n:], notices(b))
	}
	enter(m, "/files")
	if txt := notices(b); strings.Count(txt, "[1] deleted by its author") < 2 || !strings.Contains(txt, "[2] keep.txt") {
		t.Fatalf("/files:\n%s", txt)
	}
	// a filter leaves deleted files out
	k := len(b.items)
	enter(m, "/files txt")
	if txt := notices(&buffer{items: b.items[k:]}); strings.Contains(txt, "deleted") || !strings.Contains(txt, "[2] keep.txt") {
		t.Fatalf("filtered:\n%s", txt)
	}

	// a deleted file the session never numbered is not listed at all
	m2, fb2 := setupDemo(t, 0)
	gone := fb2.AddMessage(model.Message{Buffer: "#demo", Author: FakeSelfID, Nick: "me", Mine: true, Kind: model.KindFile,
		File: &model.FileRef{CID: fakeCID(), Name: "never.txt", Size: 1}})
	if err := fb2.Delete(context.Background(), "#demo", gone.ID); err != nil {
		t.Fatal(err)
	}
	pump(m2, fb2)
	m2.focusName("#demo")
	enter(m2, "/files")
	if txt := notices(m2.current()); strings.Contains(txt, "never.txt") || strings.Contains(txt, "[1]") ||
		!strings.Contains(txt, "no files in #demo yet") {
		t.Fatalf("never numbered:\n%s", txt)
	}
}
