package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

const (
	sidebarMaxW    = 22
	sidebarMinTerm = 40 // hide the sidebar below this terminal width
	headerMinTerm  = 5  // hide the header bar below this terminal height
	sidebarPrefix  = 3  // "▌1 " before a buffer title
	badgeReserve   = 5  // room kept for an unread badge (" 99! ")
	tagReserve     = 4  // room for a channel tag (" pub " / " hid ")
)

// layout is the screen geometry. View draws from it and mouse handling
// hit-tests against it, so both always agree.
//
//	row headerY          header bar (channel title, members)  [h >= 5]
//	rows mainY..+mainH   sidebar (x < sideW) │ timeline (x >= tlX = sideW+2)
//	                     │ members (x >= memX, channels only, members.go)
//	row inputY           sidebar │ input line (x >= tlX)
//	row statusY          sidebar │ status bar (x >= tlX)       [h >= 2]
//
// The sidebar runs down to the last row (sideH rows), so the input sits
// right under the timeline it writes to.
type layout struct {
	w, h int

	headerY      int // -1: hidden
	mainY, mainH int
	statusY      int // -1: hidden
	inputY       int // -1: nothing at all (h <= 0)

	sideW   int // 0: no sidebar; else it spans x in [0, sideW), separator at x = sideW
	sideH   int // sidebar rows: from mainY to the bottom
	tlX     int // first timeline column
	tlW     int // timeline width (>= 1)
	sideOff int // index of the buffer drawn on the first sidebar row
	memW    int // 0: no member panel; else it spans x in [memX, w), separator at x = memX
	memX    int
	nBuf    int

	pop   pickerBox // emoticon popup over the timeline (picker.go)
	cmd   cmdBox    // command popup or syntax hint (cmdpopup.go)
	path  pathBox   // /share and /open path popup (pathpopup.go)
	buf   bufBox    // /buffer popup (bufpopup.go)
	below belowBox  // "new below" badge (nav.go)
}

func (m *Model) layout() layout {
	l := layout{w: m.width, h: m.height, headerY: -1, statusY: -1, inputY: -1, nBuf: len(m.buffers), tlW: 1}
	if l.w <= 0 || l.h <= 0 {
		return l
	}
	l.inputY = l.h - 1
	if l.h >= 2 {
		l.inputY, l.statusY = l.h-2, l.h-1
	}
	if l.h >= headerMinTerm {
		l.headerY = 0
		l.mainY = 1
	}
	l.mainH = max(l.h-l.mainY-1-boolInt(l.statusY >= 0), 0)
	if l.mainH > 0 {
		l.sideW = m.sidebarWidth()
	}
	if l.sideW > 0 {
		l.tlX = l.sideW + 2 // separator and one blank column
		l.sideH = l.h - l.mainY
	}
	l.memW = m.membersWidth(l.mainH)
	l.memX = l.w - l.memW
	l.tlW = max(l.w-l.tlX-l.memW, 1)
	m.fitInput(l)
	l.sideOff = max(min(m.sideOff, l.nBuf-l.sideH), 0)
	l.pop = m.pickerGeometry(l)
	l.path = m.pathGeometry(l)
	l.buf = m.bufGeometry(l)
	l.cmd = m.cmdGeometry(l) // after path and buf: their popups replace the hint
	l.below = m.belowGeometry(l)
	return l
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// sidebarWidth is the sidebar width for the current terminal (0 = hidden).
// It reserves room for an unread badge so the pane does not jump when one
// appears.
func (m *Model) sidebarWidth() int {
	if m.width < sidebarMinTerm {
		return 0
	}
	w := 10
	for _, b := range m.buffers {
		n := sidebarPrefix + lipgloss.Width(b.title) + badgeReserve
		if !b.isStatus() {
			n += tagReserve
		}
		if n > w {
			w = n
		}
	}
	return min(w, sidebarMaxW, m.width/4)
}

// bufferAt returns the index of the buffer whose sidebar row is at (x, y),
// or -1.
func (l layout) bufferAt(x, y int) int {
	if !l.inSidebar(x, y) {
		return -1
	}
	if i := l.sideOff + y - l.mainY; i < l.nBuf {
		return i
	}
	return -1
}

func (l layout) inMain(y int) bool { return l.mainH > 0 && y >= l.mainY && y < l.mainY+l.mainH }

func (l layout) inSidebar(x, y int) bool {
	return l.sideW > 0 && x >= 0 && x < l.sideW && y >= l.mainY && y < l.mainY+l.sideH
}

// bottomW is the width of the input and status rows (right of the sidebar).
func (l layout) bottomW() int { return max(l.w-l.tlX, 1) }

func (l layout) inTimeline(x, y int) bool { return x >= l.tlX && x < l.tlX+l.tlW && l.inMain(y) }

// window is the visible part of a buffer's rendered timeline: rows
// lines[start:end] are drawn after pad empty rows (short buffers stick to
// the bottom).
type window struct {
	lines  []string
	owners []*item // owners[i] is the item lines[i] belongs to (nil: divider)
	start  int
	end    int
	pad    int
}

// timelineWindow clamps the scroll of the current buffer and returns what
// is visible in the timeline of l.
func (m *Model) timelineWindow(l layout) window {
	b := m.current()
	lines, owners := m.bufferRows(b)
	b.scroll = max(min(b.scroll, len(lines)-l.mainH), 0)
	end := len(lines) - b.scroll
	start := max(end-l.mainH, 0)
	return window{lines: lines, owners: owners, start: start, end: end, pad: l.mainH - (end - start)}
}

// rowAt returns the rendered timeline row at screen row y, or "".
func (w window) rowAt(l layout, y int) string {
	r := y - l.mainY - w.pad
	if !l.inMain(y) || r < 0 || w.start+r >= w.end {
		return ""
	}
	return w.lines[w.start+r]
}

// itemAt returns the timeline item drawn at screen row y, or nil.
func (w window) itemAt(l layout, y int) *item {
	r := y - l.mainY - w.pad
	if !l.inMain(y) || r < 0 || w.start+r >= w.end {
		return nil
	}
	return w.owners[w.start+r]
}

// revealCur scrolls the sidebar so the current buffer is visible.
func (m *Model) revealCur() {
	l := m.layout()
	if l.sideH <= 0 {
		return
	}
	if m.cur < l.sideOff {
		m.sideOff = m.cur
	} else if m.cur >= l.sideOff+l.sideH {
		m.sideOff = m.cur - l.sideH + 1
	} else {
		m.sideOff = l.sideOff
	}
}

// fitInput sizes the input line for l. When the timeline aligns its nick
// column, the prompt is padded so typed text starts in the message body
// column, the ">" standing where the timeline has its "│".
func (m *Model) fitInput(l layout) {
	m.input.Prompt = "> "
	if l.tlW >= alignMinW {
		m.input.Prompt = strings.Repeat(" ", bodyCol-2) + "> "
	}
	m.input.Width = max(l.bottomW()-lipgloss.Width(m.input.Prompt)-1, 1)
}
