package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/thegriglat/meshirc/internal/chat"
	"github.com/thegriglat/meshirc/internal/model"
)

// fileState is what the UI knows about a shared file in this session.
type fileState int

const (
	fileRemote      fileState = iota // not downloaded (in this session)
	fileDownloading                  // Get in flight: pct
	fileSaved                        // downloaded to path
	fileLocal                        // shared from this machine: path is the original
	fileFailed                       // last download failed: err
)

// fileEntry is one file of a buffer. Entries are numbered in the order the
// buffer first shows them in this session (live, initial history, then older
// pages as they are loaded) and the numbers never change: older history
// loaded later gets the next free numbers instead of shifting the ones the
// user has already seen and may be typing. Several messages with the same
// CID share one entry (and number).
type fileEntry struct {
	num  int
	ref  model.FileRef
	from string // display nick of the first sender
	mine bool
	ts   time.Time // when the first message with it was sent

	state    fileState
	pct      int
	path     string
	err      string
	openWhen bool // open as soon as the download completes
	deleted  bool // its message was retracted by the author
	ver      int  // bumped on every change; invalidates render caches
}

func (e *fileEntry) changed() { e.ver++ }

// registerFile returns the entry for the file message m, creating and
// numbering it on first sight.
func (b *buffer) registerFile(m *model.Message) *fileEntry {
	e := b.fileByCID[m.File.CID]
	if e == nil {
		b.files = append(b.files, nil)
		e = &fileEntry{num: len(b.files), ref: *m.File, from: displayNick(m.Nick, m.Author), mine: m.Mine, ts: m.TS}
		b.files[e.num-1] = e
		b.fileByCID[m.File.CID] = e
		if p, ok := b.sharedFrom[m.File.CID]; ok {
			e.state, e.path = fileLocal, p
			delete(b.sharedFrom, m.File.CID)
		}
	}
	if m.ID != "" {
		b.fileMsgs[m.ID] = e
	}
	return e
}

// fileByNum resolves a file number; 0 means the newest file in the
// timeline (by message order, not by number).
func (b *buffer) fileByNum(n int) (*fileEntry, error) {
	if n == 0 {
		for i := len(b.items) - 1; i >= 0; i-- {
			if f := b.items[i].file; f != nil && b.items[i].kind == itemMsg {
				return f, nil
			}
		}
		for i := len(b.files) - 1; i >= 0; i-- { // timeline cleared
			if !b.files[i].deleted {
				return b.files[i], nil
			}
		}
		return nil, errors.New("no files in this buffer yet")
	}
	if n < 1 || n > len(b.files) {
		return nil, fmt.Errorf("no file %d here (/files lists them)", n)
	}
	if b.files[n-1].deleted {
		return nil, fmt.Errorf("file %d was deleted by its author", n)
	}
	return b.files[n-1], nil
}

// fileByPrefix returns the only file whose CID starts with prefix, or nil.
func (b *buffer) fileByPrefix(prefix string) *fileEntry {
	var found *fileEntry
	for _, e := range b.files {
		if e.deleted {
			continue
		}
		if strings.HasPrefix(e.ref.CID, prefix) {
			if found != nil {
				return nil
			}
			found = e
		}
	}
	return found
}

// fileLine is the timeline body of a file message: number, name, size and
// what can be done with it.
func fileLine(e *fileEntry) string {
	head := fmt.Sprintf("[%d] %s  %s  ", e.num, sanitize(e.ref.Name), humanSize(e.ref.Size))
	return head + e.status(true)
}

// status describes the state of e; hints adds what a click or command does.
func (e *fileEntry) status(hints bool) string {
	n := e.num
	switch e.state {
	case fileDownloading:
		s := fmt.Sprintf("downloading %d%%", e.pct)
		if e.openWhen {
			s += ", opens when done"
		}
		return s
	case fileSaved, fileLocal:
		verb := "saved"
		if e.state == fileLocal {
			verb = "shared from"
		}
		s := verb + " " + tildePath(e.path)
		if hints {
			s += fmt.Sprintf(" - click or /open %d", n)
		}
		return s
	case fileFailed:
		s := "failed: " + e.err
		if hints {
			s += fmt.Sprintf(" - click or /get %d to retry", n)
		}
		return s
	}
	if hints {
		return fmt.Sprintf("- click or /get %d", n)
	}
	return "not downloaded"
}

// tildePath shortens a path under the home directory to ~/...
func tildePath(p string) string {
	p = sanitize(p)
	h, err := homeDir()
	if err != nil || h == "" {
		return p
	}
	if rel, err := filepath.Rel(h, p); err == nil && rel != "." && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel) {
		return "~" + string(filepath.Separator) + rel
	}
	return p
}

// --- events ---

// xferFailedMsg reports that a Get call itself failed (nothing was started).
type xferFailedMsg struct {
	buffer string
	cid    string
	err    error
}

// handleTransfer applies a transfer event. Downloads of files shown in the
// buffer update the file's own line (no progress lines); the final "saved"
// and failures are also added as lines. Other transfers (uploads, unknown
// files) show one line per transfer that is updated in place.
func (m *Model) handleTransfer(ev chat.Event) tea.Cmd {
	x := ev.Xfer
	_, b := m.find(ev.Buffer)
	kind := itemTransfer
	if ev.Type == chat.EvError {
		kind = itemError
	}
	if x != nil && !x.Upload && b == nil {
		// a download started from a /files all row of a buffer that is
		// not open
		if d := m.detached[ev.Buffer]; d != nil && d.fileByCID[x.CID] != nil {
			return m.applyDownload(d, d.fileByCID[x.CID], ev)
		}
	}
	if x == nil || b == nil || ev.Buffer == "" {
		m.addLine(ev.Buffer, kind, ev.Text)
		return nil
	}
	if x.Upload && x.State == chat.XferDone && x.CID != "" && x.Path != "" {
		if e := b.fileByCID[x.CID]; e != nil {
			e.state, e.path = fileLocal, x.Path
			e.changed()
		} else {
			b.sharedFrom[x.CID] = x.Path
		}
	}
	if e := b.fileByCID[x.CID]; e != nil && !x.Upload {
		return m.applyDownload(b, e, ev)
	}
	// one line per transfer, rewritten as it progresses
	if it := b.xferLines[x.ID]; it != nil && x.ID != 0 {
		if x.State == chat.XferActive {
			it.text, it.cache = sanitize(ev.Text), nil
			return nil
		}
		delete(b.xferLines, x.ID)
		if kind == itemTransfer {
			it.text, it.cache = sanitize(ev.Text), nil
			return nil
		}
	}
	m.addLine(ev.Buffer, kind, ev.Text)
	if x.State == chat.XferActive && x.ID != 0 {
		b.xferLines[x.ID] = b.items[len(b.items)-1]
	}
	return nil
}

func (m *Model) applyDownload(b *buffer, e *fileEntry, ev chat.Event) tea.Cmd {
	x := ev.Xfer
	defer e.changed()
	switch x.State {
	case chat.XferActive:
		e.state, e.pct = fileDownloading, x.Percent()
	case chat.XferDone:
		e.state, e.path, e.pct = fileSaved, x.Path, 100
		m.addLine(b.name, itemTransfer, ev.Text)
		if e.openWhen {
			e.openWhen = false
			return m.launch(b.name, x.Path)
		}
	case chat.XferFailed:
		e.state, e.err, e.openWhen = fileFailed, sanitize(x.Err), false
		m.addLine(b.name, itemError, ev.Text)
	}
	return nil
}

func (m *Model) applyXferFailed(msg xferFailedMsg) {
	m.addLine(msg.buffer, itemError, msg.err.Error())
	b := m.fileBuffer(msg.buffer, false)
	if b == nil {
		return
	}
	if e := b.fileByCID[msg.cid]; e != nil && e.state == fileDownloading {
		e.state, e.err, e.openWhen = fileFailed, msg.err.Error(), false
		e.changed()
	}
}

// --- actions ---

// download starts a Get of e into dir ("" = default); open: open it once
// saved.
func (m *Model) download(b *buffer, e *fileEntry, dir string, open bool) tea.Cmd {
	if e.state == fileDownloading {
		if open && !e.openWhen {
			e.openWhen = true
			e.changed()
			m.addLine(b.name, itemNotice, fmt.Sprintf("%s is downloading, it opens when done", sanitize(e.ref.Name)))
			return nil
		}
		m.addLine(b.name, itemNotice, fmt.Sprintf("%s is already downloading (%d%%)", sanitize(e.ref.Name), e.pct))
		return nil
	}
	e.state, e.pct, e.err, e.openWhen = fileDownloading, 0, "", open
	e.changed()
	be, name, cid := m.b, b.name, e.ref.CID
	ctx := m.ctx
	return func() tea.Msg {
		if err := be.Get(ctx, name, cid, dir); err != nil {
			return xferFailedMsg{buffer: name, cid: cid, err: err}
		}
		return nil
	}
}

// openEntry opens a downloaded (or own) file, downloading it first when it
// is not on disk.
func (m *Model) openEntry(b *buffer, e *fileEntry) tea.Cmd {
	if e.state == fileSaved || e.state == fileLocal {
		if isRegularFile(e.path) {
			return m.launch(b.name, e.path)
		}
		m.addLine(b.name, itemNotice, tildePath(e.path)+" is gone, downloading again")
		e.state = fileRemote
	}
	return m.download(b, e, "", true)
}

// clickFile: a click on a file line opens it when it is on disk, else
// downloads it (a click during a download asks to open it when done).
func (m *Model) clickFile(b *buffer, e *fileEntry) tea.Cmd {
	switch e.state {
	case fileSaved, fileLocal, fileDownloading:
		return m.openEntry(b, e)
	}
	return m.download(b, e, "", false)
}

// getFile runs /get N or /get (newest) in b.
func (m *Model) getFile(b *buffer, num int, dir string) tea.Cmd {
	e, err := b.fileByNum(num)
	if err != nil {
		m.addLine(b.name, itemError, err.Error())
		return nil
	}
	if dir == "" && (e.state == fileSaved || e.state == fileLocal) && isRegularFile(e.path) {
		m.addLine(b.name, itemNotice, fmt.Sprintf("%s is already at %s (/open %d)", sanitize(e.ref.Name), tildePath(e.path), e.num))
		return nil
	}
	return m.download(b, e, dir, false)
}

// openPath opens a file with the system's default program without waiting
// for it; overridable in tests.
var openPath = systemOpen

// launch opens path in the background; failures go to buffer.
func (m *Model) launch(buffer, path string) tea.Cmd {
	return func() tea.Msg {
		if err := openPath(path); err != nil {
			return lineMsg{buffer: buffer, err: fmt.Errorf("open %s: %w", tildePath(path), err)}
		}
		return lineMsg{buffer: buffer, text: "opened " + tildePath(path)}
	}
}

// --- /files ---

// filesMsg carries the result of Backend.Files for /files.
type filesMsg struct {
	here   string // the buffer /files was typed in (the list goes there)
	all    bool   // every buffer
	filter string // part of the file name, "" = all files
	msgs   []model.Message
}

// filesCmd runs /files [all] [filter] typed in here: the file messages
// come from the backend's store, so the list covers the whole cached
// history, not only what the timeline has loaded.
func (m *Model) filesCmd(here string, all bool, filter string) tea.Cmd {
	be := m.b
	scope := here
	if all {
		scope = ""
	}
	return m.do(here, func(context.Context) (tea.Msg, error) {
		msgs, err := be.Files(scope)
		if err != nil {
			return nil, err
		}
		return filesMsg{here: here, all: all, filter: filter, msgs: msgs}, nil
	})
}

// fileBuffer returns the buffer called name: an open one, else a detached
// one that only keeps file numbers for /files all (ensure adopts it when the
// buffer is opened later, so the numbers stay). create: make a detached
// buffer if there is none.
func (m *Model) fileBuffer(name string, create bool) *buffer {
	if _, b := m.find(name); b != nil {
		return b
	}
	if b := m.detached[name]; b != nil || !create || name == "" {
		return b
	}
	b := newBuffer(name, m.bufferTitle(name))
	m.detached[name] = b
	return b
}

// showFiles registers the listed files in their buffers (unknown ones get
// the next free numbers; numbers already given never change) and prints the
// list in the buffer /files was typed in.
func (m *Model) showFiles(msg filesMsg) {
	for i := range msg.msgs {
		fm := &msg.msgs[i]
		if fm.Kind != model.KindFile || fm.File == nil || fm.File.CID == "" || fm.Buffer == "" {
			continue
		}
		if b := m.fileBuffer(fm.Buffer, true); b != nil {
			b.registerFile(fm)
		}
	}
	if !msg.all {
		b := m.fileBuffer(msg.here, false)
		if b == nil {
			return
		}
		if rows := b.listed(msg.filter); len(rows) > 0 {
			m.addLine(msg.here, itemNotice, fmt.Sprintf("files in %s%s:", b.title, matching(msg.filter)))
			m.addFileRows(msg.here, b, rows, false)
			return
		}
		if msg.filter == "" {
			m.addLine(msg.here, itemNotice, "no files in "+b.title+" yet")
		} else {
			m.addLine(msg.here, itemNotice, fmt.Sprintf("no files%s in %s", matching(msg.filter), b.title))
		}
		return
	}
	// every buffer: open ones in sidebar order, then the detached ones
	bufs := append([]*buffer(nil), m.buffers[1:]...)
	var names []string
	for n := range m.detached {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		bufs = append(bufs, m.detached[n])
	}
	shown := 0
	for _, b := range bufs {
		rows := b.listed(msg.filter)
		if len(rows) == 0 {
			continue
		}
		shown++
		head := fmt.Sprintf("files in %s%s:", b.title, matching(msg.filter))
		if b.name != msg.here {
			head = fmt.Sprintf("files in %s%s (click a line, or /get N in %s):", b.title, matching(msg.filter), b.title)
		}
		m.addLine(msg.here, itemNotice, head)
		m.addFileRows(msg.here, b, rows, true)
	}
	if shown == 0 {
		m.addLine(msg.here, itemNotice, fmt.Sprintf("no files%s yet", matching(msg.filter)))
	}
}

func matching(filter string) string {
	if filter == "" {
		return ""
	}
	return fmt.Sprintf(" matching %q", sanitize(filter))
}

// listed returns the files of b to list: all of them, deleted ones as
// placeholders, or with a filter the ones whose name contains it (case
// insensitive; deleted ones are left out).
func (b *buffer) listed(filter string) []*fileEntry {
	if filter == "" {
		return b.files
	}
	f := strings.ToLower(filter)
	var out []*fileEntry
	for _, e := range b.files {
		if !e.deleted && strings.Contains(strings.ToLower(e.ref.Name), f) {
			out = append(out, e)
		}
	}
	return out
}

// addFileRows adds one row per file of b to the buffer here. A click on a
// row acts on the file in b (see handleMouse); rows re-render as its state
// changes. tag: start each row with the title of b.
func (m *Model) addFileRows(here string, b *buffer, rows []*fileEntry, tag bool) {
	t := m.lineTarget(here)
	if t == nil {
		t = m.status()
	}
	for _, e := range rows {
		it := &item{kind: itemNotice, ts: time.Now(), file: e, fileBuf: b, fileTag: tag}
		it.text = it.fileRowText()
		m.appendItem(t, it)
	}
}

// fileRowText is the text of a /files row: number, name, size, sender,
// date and state.
func (it *item) fileRowText() string {
	e := it.file
	s := fmt.Sprintf("[%d] ", e.num)
	if it.fileTag && it.fileBuf != nil {
		s = it.fileBuf.title + " " + s
	}
	if e.deleted {
		return s + "deleted by its author"
	}
	s += fmt.Sprintf("%s  %s  from %s", sanitize(e.ref.Name), humanSize(e.ref.Size), e.from)
	if d := shortDate(e.ts); d != "" {
		s += "  " + d
	}
	return s + "  " + e.status(false)
}

// shortDate formats t in local time: the time of day for today, month, day
// and time this year, the date otherwise.
func shortDate(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	t, now := t.Local(), time.Now()
	switch {
	case t.Year() == now.Year() && t.YearDay() == now.YearDay():
		return t.Format("15:04")
	case t.Year() == now.Year():
		return t.Format("Jan 2 15:04")
	}
	return t.Format("2006-01-02")
}

// --- drag-and-drop confirmation ---

// shareAsk is a pending "share these files?" question: Enter shares, Esc
// puts the line back into the input.
type shareAsk struct {
	line   string   // the input as typed or pasted
	paths  []string // existing regular files
	buffer string   // where they go
	asText bool     // not a channel: the question is whether to send the line as text
	prompt string

	// block: a multi-line paste waiting to be sent as a block (block.go);
	// paste is the key message to replay into the input on Esc.
	block string
	paste tea.KeyMsg
}

// askShare turns an input line that is all paths into a question.
func (m *Model) askShare(line string, paths []string) {
	b := m.current()
	if b.isStatus() {
		m.input.SetValue(line)
		m.input.CursorEnd()
		m.addLine("", itemError, "to share files, drop them in a channel buffer")
		return
	}
	a := &shareAsk{line: line, paths: paths, buffer: b.name}
	var total int64
	var names []string
	for _, p := range paths {
		if fi, err := os.Stat(p); err == nil {
			total += fi.Size()
		}
		names = append(names, sanitize(filepath.Base(p)))
	}
	what := fmt.Sprintf("%s (%s)", names[0], humanSize(total))
	if len(paths) > 1 {
		list := strings.Join(names, ", ")
		if len(names) > 3 {
			list = strings.Join(names[:3], ", ") + ", ..."
		}
		what = fmt.Sprintf("%d files: %s (%s)", len(paths), list, humanSize(total))
	}
	if b.isChannel() {
		a.prompt = fmt.Sprintf("share %s to %s? Enter - yes, Esc - no", what, b.title)
	} else {
		a.asText = true
		a.prompt = fmt.Sprintf("files can be shared only in channels; send the path of %s as text? Enter - yes, Esc - no", what)
	}
	m.ask = a
	m.input.SetValue("")
}

// answerShare handles Enter (yes) or Esc (no) on a pending question.
func (m *Model) answerShare(yes bool) tea.Cmd {
	a := m.ask
	m.ask = nil
	if a.block != "" {
		return m.answerBlock(a, yes)
	}
	if !yes {
		m.input.SetValue(a.line)
		m.input.CursorEnd()
		if !a.asText {
			m.declined = a.line
			m.addLine(a.buffer, itemNotice, "not shared; press Enter again to send it as text")
		}
		return nil
	}
	if a.asText {
		return m.execute(Command{Kind: CmdText, Text: a.line})
	}
	return m.share(a.buffer, a.paths)
}

// share shares paths to channel buffer.
func (m *Model) share(buffer string, paths []string) tea.Cmd {
	be := m.b
	var cmds []tea.Cmd
	for _, p := range paths {
		m.addLine(buffer, itemNotice, "sharing "+tildePath(p)+" ...")
		cmds = append(cmds, m.do(buffer, func(ctx context.Context) (tea.Msg, error) {
			return nil, be.Share(ctx, buffer, p)
		}))
	}
	return tea.Batch(cmds...)
}
