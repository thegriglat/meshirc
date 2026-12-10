package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Emoticon picker: typing ':' at the start of the input or after a space
// (not in a command) opens a popup of ASCII emoticons above the input,
// filtered by the letters typed after ':'. Up/Down (Ctrl+P/Ctrl+N) select,
// Tab/Enter insert, Esc or any character that matches no name closes it and
// leaves the text as typed.

const pickerMaxRows = 8 // visible items

// picker is the popup state; the query is the input between start+1 and
// the cursor.
type picker struct {
	open  bool
	start int // rune index of the ':' in the input
	query string
	sel   int // selected match
	off   int // first visible match
}

// popBox is the geometry of a bordered list popup (part of layout): outer
// rectangle, rows visible items from item off. Shared by the emoticon
// picker and the command popup (cmdpopup.go).
type popBox struct {
	ok         bool
	x, y, w, h int
	rows, off  int
}

func (p popBox) contains(x, y int) bool {
	return p.ok && x >= p.x && x < p.x+p.w && y >= p.y && y < p.y+p.h
}

// itemAt returns the list index drawn at (x, y), or -1.
func (p popBox) itemAt(x, y int) int {
	if r := y - p.y - 1; p.contains(x, y) && r >= 0 && r < p.rows {
		return p.off + r
	}
	return -1
}

// wheel scrolls a list of n items one row and keeps sel visible; it
// returns the new off and sel.
func (p popBox) wheel(n, sel int, up bool) (off, nsel int) {
	d := 1
	if up {
		d = -1
	}
	off = max(min(p.off+d, n-p.rows), 0)
	return off, max(min(sel, off+p.rows-1), off)
}

// follow returns the first visible item so that sel is in view.
func follow(off, sel, rows int) int {
	if rows <= 0 {
		return off
	}
	if sel < off {
		return sel
	}
	if sel >= off+rows {
		return sel - rows + 1
	}
	return off
}

// popupFrame renders a bordered list of n items, p.h rows of exactly p.w
// cells; item renders entry i into cw cells. The bottom border shows
// "sel/n" when not all items fit.
func popupFrame(p popBox, n, sel int, item func(i, cw int) string) []string {
	cw := p.w - 2
	bs := styleDim
	out := make([]string, 0, p.h)
	out = append(out, bs.Render("┌"+strings.Repeat("─", cw)+"┐"))
	for i := 0; i < p.rows; i++ {
		out = append(out, bs.Render("│")+item(p.off+i, cw)+bs.Render("│"))
	}
	bottom := strings.Repeat("─", cw)
	if n > p.rows {
		if c := fmt.Sprintf(" %d/%d ", sel+1, n); len(c) < cw {
			bottom = strings.Repeat("─", cw-len(c)-1) + c + "─"
		}
	}
	return append(out, bs.Render("└"+bottom+"┘"))
}

// overlay draws box (rows of exactly w cells) over the screen rows with
// its top left corner at (x, y); rows[y] is screen row y, sw the screen
// width.
func overlay(rows []string, x, y, w, sw int, box []string) []string {
	for i, pr := range box {
		yy := y + i
		if yy < 0 || yy >= len(rows) {
			continue
		}
		left := fit(ansi.Truncate(rows[yy], x, ""), x)
		right := ansi.TruncateLeft(rows[yy], x+w, "")
		rows[yy] = fit(left+"\x1b[0m"+pr+"\x1b[0m"+right, sw)
	}
	return rows
}

// pickerBox is the emoticon popup geometry.
type pickerBox struct {
	popBox
	cands []emoticon
}

func (m *Model) closePicker() { m.emo = picker{} }

// pickerQuery returns the current query if the picker is open and still
// consistent with the input.
func (m *Model) pickerQuery() (string, bool) {
	if !m.emo.open {
		return "", false
	}
	v := []rune(m.input.Value())
	p := min(m.input.Position(), len(v))
	s := m.emo.start
	if s >= p || v[s] != ':' || (s > 0 && v[s-1] != ' ') || strings.HasPrefix(string(v), "/") {
		return "", false
	}
	q := v[s+1 : p]
	for _, r := range q {
		if !emoQueryRune(r) {
			return "", false
		}
	}
	return string(q), true
}

// pickerKey handles a key while the picker is open; false lets the normal
// handling run (after which pickerSync updates the picker).
func (m *Model) pickerKey(k tea.KeyMsg) bool {
	q, ok := m.pickerQuery()
	if !ok {
		m.closePicker()
		return false
	}
	cands := emoMatches(q)
	if len(cands) == 0 {
		m.closePicker()
		return false
	}
	switch k.Type {
	case tea.KeyUp, tea.KeyCtrlP:
		m.pickerMove(len(cands), -1)
	case tea.KeyDown, tea.KeyCtrlN:
		m.pickerMove(len(cands), 1)
	case tea.KeyTab, tea.KeyEnter:
		m.pickerInsert(cands[min(m.emo.sel, len(cands)-1)])
	case tea.KeyEsc:
		m.closePicker()
	default:
		return false
	}
	return true
}

func (m *Model) pickerMove(n, d int) {
	m.emo.sel = (m.emo.sel + d + n) % n
	m.emo.off = follow(m.emo.off, m.emo.sel, m.layout().pop.rows)
}

// pickerInsert replaces ":query" with the emoticon and a space.
func (m *Model) pickerInsert(e emoticon) {
	v := []rune(m.input.Value())
	p := min(m.input.Position(), len(v))
	tail := string(v[p:])
	ins := string(v[:m.emo.start]) + e.text
	if !strings.HasPrefix(tail, " ") {
		ins += " "
	}
	m.input.SetValue(ins + tail)
	m.input.SetCursor(len([]rune(ins)))
	m.closePicker()
}

// pickerSync runs after the input handled k: it opens the picker when k
// typed a ':' that starts a word, and closes it when the query no longer
// matches anything.
func (m *Model) pickerSync(k tea.KeyMsg) {
	if !m.emo.open {
		if k.Type != tea.KeyRunes || k.Paste || k.Alt || !strings.ContainsRune(string(k.Runes), ':') {
			return
		}
		v := []rune(m.input.Value())
		p := min(m.input.Position(), len(v))
		s := p
		for s > 0 && v[s-1] != ' ' {
			s--
		}
		if s == p || v[s] != ':' || s < p-len(k.Runes) {
			return
		}
		m.emo = picker{open: true, start: s}
	}
	q, ok := m.pickerQuery()
	if !ok || len(emoMatches(q)) == 0 {
		m.closePicker()
		return
	}
	if q != m.emo.query {
		m.emo.query, m.emo.sel, m.emo.off = q, 0, 0
	}
}

// pickerGeometry places the popup over the bottom of the timeline, its left
// edge under the ':' in the input when there is room.
func (m *Model) pickerGeometry(l layout) pickerBox {
	q, ok := m.pickerQuery()
	if !ok || l.mainH < 3 {
		return pickerBox{}
	}
	cands := emoMatches(q)
	if len(cands) == 0 {
		return pickerBox{}
	}
	tw, nw := 0, 0
	for _, e := range cands {
		tw = max(tw, len(e.text))
		nw = max(nw, len(e.name))
	}
	w := min(1+tw+2+nw+1+2, l.tlW)
	if w < 6 {
		return pickerBox{}
	}
	rows := min(len(cands), pickerMaxRows, l.mainH-2)
	h := rows + 2
	v := []rune(m.input.Value())
	x := lipgloss.Width(m.input.Prompt) + lipgloss.Width(string(v[:m.emo.start]))
	x = max(min(l.tlX+x, l.w-w), l.tlX)
	return pickerBox{popBox: popBox{
		ok: true, x: x, y: l.mainY + l.mainH - h, w: w, h: h, rows: rows,
		off: max(min(m.emo.off, len(cands)-rows), 0),
	}, cands: cands}
}

// pickerRows renders the popup, p.h rows of exactly p.w cells.
func (m *Model) pickerRows(p pickerBox) []string {
	return popupFrame(p.popBox, len(p.cands), m.emo.sel, func(idx, cw int) string {
		e := p.cands[idx]
		base := lipgloss.NewStyle()
		if idx == m.emo.sel {
			base = styleSel
		}
		return renderBar(cw, base, []seg{{" " + e.text, styleText.Bold(idx == m.emo.sel)}}, []seg{{"  " + e.name + " ", styleDim}})
	})
}

// drawPicker overlays the popup on the screen rows (rows[y] is screen row y).
func (m *Model) drawPicker(l layout, rows []string) []string {
	p := l.pop
	if !p.ok {
		return rows
	}
	return overlay(rows, p.x, p.y, p.w, l.w, m.pickerRows(p))
}

// pickerMouse handles mouse events over the popup: a click on an item
// inserts it, the wheel scrolls the list. Events elsewhere are not taken.
func (m *Model) pickerMouse(l layout, ev tea.MouseMsg) bool {
	p := l.pop
	if !p.contains(ev.X, ev.Y) {
		return false
	}
	if ev.Action != tea.MouseActionPress {
		return true
	}
	switch ev.Button {
	case tea.MouseButtonWheelUp, tea.MouseButtonWheelDown:
		m.emo.off, m.emo.sel = p.wheel(len(p.cands), m.emo.sel, ev.Button == tea.MouseButtonWheelUp)
	case tea.MouseButtonLeft:
		if i := p.itemAt(ev.X, ev.Y); i >= 0 {
			m.pickerInsert(p.cands[i])
		}
	}
	return true
}
