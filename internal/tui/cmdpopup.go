package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// Command popup: while the input is a lone "/word" that was typed, a list
// of matching commands (usage and description, from the command table)
// floats over the timeline. Up/Down (Ctrl+P/Ctrl+N) select, Tab inserts
// "/name ", Enter too, except on an exact command that runs without
// arguments ("/quit", "/q", "/part"): that is submitted as usual. Esc
// closes the list until the line stops being a lone "/word"; a click on an
// item inserts it. Once a space follows a known command, a one-line syntax
// hint replaces the list.

const cmdDescMaxW = 56 // description column cap of the popup

// cmdPopup is the popup state.
type cmdPopup struct {
	typed  string // input value after the last typing key: the list follows typing only
	query  string // the query sel belongs to
	sel    int
	off    int
	hidden bool // Esc: closed for this "/word"
}

// cmdBox is the popup geometry (part of layout): the list, or the hint row.
type cmdBox struct {
	popBox
	cands []*cmdSpec
	hint  string // syntax hint drawn on row hintY of the timeline ("" = none)
	hintY int
}

// cmdWord returns the query of a lone "/word" input (lowercase letters
// only; "//text" and "/2" are not commands to look up).
func cmdWord(v string) (string, bool) {
	if !strings.HasPrefix(v, "/") || len(v) < 1 {
		return "", false
	}
	q := strings.ToLower(v[1:])
	for _, r := range q {
		if r < 'a' || r > 'z' {
			return "", false
		}
	}
	return q, true
}

// cmdList returns the candidates when the list is shown.
func (m *Model) cmdList() []*cmdSpec {
	v := m.input.Value()
	if m.ask != nil || m.cmdp.hidden || v != m.cmdp.typed {
		return nil
	}
	q, ok := cmdWord(v)
	if !ok {
		return nil
	}
	return cmdMatches(q)
}

// cmdHint returns the command whose arguments are being typed, or nil.
func (m *Model) cmdHint() *cmdSpec {
	v := m.input.Value()
	if m.ask != nil || !strings.HasPrefix(v, "/") || strings.HasPrefix(v, "//") {
		return nil
	}
	name, _, ok := strings.Cut(v[1:], " ")
	if !ok {
		return nil
	}
	return lookupCmd(strings.ToLower(name))
}

// cmdSel is the selected index among n candidates.
func (m *Model) cmdSel(n int) int { return max(min(m.cmdp.sel, n-1), 0) }

// cmdPopupKey handles a key while the list is shown; false lets the normal
// handling run.
func (m *Model) cmdPopupKey(k tea.KeyMsg) bool {
	cands := m.cmdList()
	if len(cands) == 0 {
		return false
	}
	sel := m.cmdSel(len(cands))
	switch k.Type {
	case tea.KeyUp, tea.KeyCtrlP, tea.KeyDown, tea.KeyCtrlN:
		d := 1
		if k.Type == tea.KeyUp || k.Type == tea.KeyCtrlP {
			d = -1
		}
		m.cmdp.sel = (sel + d + len(cands)) % len(cands)
		m.cmdp.off = follow(m.cmdp.off, m.cmdp.sel, m.layout().cmd.rows)
	case tea.KeyTab:
		m.cmdInsert(cands[sel])
	case tea.KeyEnter:
		q, _ := cmdWord(m.input.Value())
		if c := cands[sel]; c.bare && lookupCmd(q) == c {
			return false // a complete command: run it
		}
		m.cmdInsert(cands[sel])
	case tea.KeyEsc:
		m.cmdp.hidden = true
	default:
		return false
	}
	return true
}

// cmdInsert replaces the input with "/name ".
func (m *Model) cmdInsert(c *cmdSpec) {
	m.input.SetValue("/" + c.name + " ")
	m.input.CursorEnd()
	m.cmdp = cmdPopup{}
	m.comp = completion{}
	m.pathSync() // "/share ": the path popup lists the current directory
	m.bufSync()  // "/buffer ": the buffer popup lists all buffers
}

// cmdSync runs after the input handled a typing key.
func (m *Model) cmdSync() {
	v := m.input.Value()
	m.cmdp.typed = v
	q, ok := cmdWord(v)
	if !ok {
		m.cmdp.hidden = false
	}
	if q != m.cmdp.query {
		m.cmdp.query, m.cmdp.sel, m.cmdp.off = q, 0, 0
	}
}

// cmdGeometry places the list over the bottom of the timeline, left-aligned
// with the input text, or the hint on the last timeline row.
func (m *Model) cmdGeometry(l layout) cmdBox {
	if l.mainH < 1 || l.path.ok || l.buf.ok {
		return cmdBox{}
	}
	if c := m.cmdHint(); c != nil {
		return cmdBox{hint: c.syntax(), hintY: l.mainY + l.mainH - 1}
	}
	cands := m.cmdList()
	if len(cands) == 0 || l.mainH < 3 {
		return cmdBox{}
	}
	uw, dw := 0, 0
	for _, c := range cands {
		uw = max(uw, lipgloss.Width(c.usageOf(c.forms[0])))
		dw = max(dw, lipgloss.Width(c.forms[0].desc))
	}
	w := min(1+uw+2+min(dw, cmdDescMaxW)+1+2, l.tlW)
	if w < 8 {
		return cmdBox{}
	}
	rows := min(len(cands), pickerMaxRows, l.mainH-2)
	h := rows + 2
	x := max(min(l.tlX+lipgloss.Width(m.input.Prompt), l.w-w), l.tlX)
	sel := m.cmdSel(len(cands))
	off := max(min(follow(m.cmdp.off, sel, rows), len(cands)-rows), 0)
	return cmdBox{
		popBox: popBox{ok: true, x: x, y: l.mainY + l.mainH - h, w: w, h: h, rows: rows, off: off},
		cands:  cands,
	}
}

// cmdRows renders the list, exactly p.h rows of p.w cells.
func (m *Model) cmdRows(p cmdBox) []string {
	uw := 0
	for _, c := range p.cands {
		uw = max(uw, lipgloss.Width(c.usageOf(c.forms[0])))
	}
	sel := m.cmdSel(len(p.cands))
	return popupFrame(p.popBox, len(p.cands), sel, func(idx, cw int) string {
		c := p.cands[idx]
		base := lipgloss.NewStyle()
		if idx == sel {
			base = styleSel
		}
		col := min(uw, max(cw-4, 1))
		f := c.forms[0]
		name := "/" + c.name
		args := ""
		if f.args != "" {
			args = " " + f.args
		}
		u := truncate(name+args, col)
		pad := strings.Repeat(" ", max(col-lipgloss.Width(u), 0))
		var left []seg
		if lipgloss.Width(u) >= lipgloss.Width(name) && strings.HasPrefix(u, name) {
			left = []seg{{" " + name, styleAccent}, {u[len(name):] + pad, styleText}}
		} else {
			left = []seg{{" " + u + pad, styleAccent}}
		}
		left = append(left, seg{"  " + f.desc, styleDim})
		return renderBar(cw, base, left, nil)
	})
}

// drawCmdPopup overlays the list or the hint on the screen rows.
func (m *Model) drawCmdPopup(l layout, rows []string) []string {
	p := l.cmd
	if p.hint != "" && l.tlW > 0 {
		bar := renderBar(l.tlW, styleSel, []seg{{" " + p.hint, styleDim}}, nil)
		return overlay(rows, l.tlX, p.hintY, l.tlW, l.w, []string{bar})
	}
	if !p.ok {
		return rows
	}
	return overlay(rows, p.x, p.y, p.w, l.w, m.cmdRows(p))
}

// cmdMouse handles mouse events over the list: a click inserts the item,
// the wheel scrolls.
func (m *Model) cmdMouse(l layout, ev tea.MouseMsg) bool {
	p := l.cmd
	if !p.contains(ev.X, ev.Y) {
		return false
	}
	if ev.Action != tea.MouseActionPress {
		return true
	}
	switch ev.Button {
	case tea.MouseButtonWheelUp, tea.MouseButtonWheelDown:
		m.cmdp.off, m.cmdp.sel = p.wheel(len(p.cands), m.cmdSel(len(p.cands)), ev.Button == tea.MouseButtonWheelUp)
	case tea.MouseButtonLeft:
		if i := p.itemAt(ev.X, ev.Y); i >= 0 {
			m.cmdInsert(p.cands[i])
		}
	}
	return true
}
