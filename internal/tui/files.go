package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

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
	if e := b.fileByCID[m.File.CID]; e != nil {
		return e
	}
	b.files = append(b.files, nil)
	e := &fileEntry{num: len(b.files), ref: *m.File, from: displayNick(m.Nick, m.Author), mine: m.Mine}
	b.files[e.num-1] = e
	b.fileByCID[m.File.CID] = e
	if p, ok := b.sharedFrom[m.File.CID]; ok {
		e.state, e.path = fileLocal, p
		delete(b.sharedFrom, m.File.CID)
	}
	return e
}

// fileByNum resolves a file number; 0 means the newest file in the
// timeline (by message order, not by number).
func (b *buffer) fileByNum(n int) (*fileEntry, error) {
	if n == 0 {
		for i := len(b.items) - 1; i >= 0; i-- {
			if f := b.items[i].file; f != nil {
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
	_, b := m.find(msg.buffer)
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

// listFiles is /files: one line per file of b.
func (m *Model) listFiles(b *buffer) {
	if len(b.files) == 0 {
		m.addLine(b.name, itemNotice, "no files in "+b.title+" yet")
		return
	}
	m.addLine(b.name, itemNotice, fmt.Sprintf("files in %s:", b.title))
	for _, e := range b.files {
		if e.deleted {
			m.addLine(b.name, itemNotice, fmt.Sprintf("[%d] deleted by its author", e.num))
			continue
		}
		m.addLine(b.name, itemNotice, fmt.Sprintf("[%d] %s  %s  from %s  %s", e.num, sanitize(e.ref.Name),
			humanSize(e.ref.Size), e.from, e.status(false)))
	}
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
