package tui

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// Buffer popup: while a "/goto text" line (or "/buffer", "/buf", "/b") is typed, the
// buffers whose title or name contains text (case-insensitive; "#" and "@"
// optional) float over the timeline with their sidebar number and unread
// badge: exact matches (and buffer N for a number) first, then prefix
// matches, then the rest, each in sidebar order. Empty text lists all.
// Up/Down (Ctrl+P/Ctrl+N, Tab/Shift+Tab) select, Enter or a click goes to
// the buffer (as "/goto N"), Esc closes the popup until the input
// changes, the wheel scrolls. Ctrl+G puts "/goto " into the input.

const bufHotkey = tea.KeyCtrlG // Ctrl+K is the input's kill-to-end

// bufPopup is the popup state.
type bufPopup struct {
	typed  string // input value after the last typing key: the popup follows typing only
	query  string // the query sel belongs to
	sel    int
	off    int
	hidden string // Esc: closed while the input is this
}

// bufBox is the popup geometry (part of layout): items are buffer indexes.
type bufBox struct {
	popBox
	items []int
}

// bufQuery returns the text after "/goto ", "/buffer ", "/buf " or "/b " and the
// length of that head, if v is such a line with a single argument.
func bufQuery(v string) (head int, q string, ok bool) {
	for _, c := range []string{"/goto ", "/buffer ", "/buf ", "/b "} {
		if len(v) >= len(c) && strings.EqualFold(v[:len(c)], c) {
			q = v[len(c):]
			if strings.ContainsAny(q, " \t") {
				return 0, "", false
			}
			return len(c), q, true
		}
	}
	return 0, "", false
}

// bufMatches ranks the buffers for query q.
func (m *Model) bufMatches(q string) []int {
	lq := strings.ToLower(q)
	tq := strings.TrimLeft(lq, "#@")
	num, numErr := strconv.Atoi(q)
	rank := func(i int) int {
		if numErr == nil && num == i+1 {
			return 0
		}
		b := m.buffers[i]
		name := strings.ToLower(b.name)
		if b.isStatus() {
			name = "status"
		}
		best := -1
		for _, c := range []string{strings.ToLower(b.title), name} {
			tc := strings.TrimLeft(c, "#@")
			r := -1
			switch {
			case c == lq || (tq != "" && tc == tq):
				r = 0
			case strings.HasPrefix(tc, tq):
				r = 1
			case strings.Contains(c, lq) || strings.Contains(tc, tq):
				r = 2
			}
			if r >= 0 && (best < 0 || r < best) {
				best = r
			}
		}
		return best
	}
	var items, ranks []int
	for i := range m.buffers {
		if r := rank(i); r >= 0 {
			items, ranks = append(items, i), append(ranks, r)
		}
	}
	sort.Stable(byRank{items, ranks})
	return items
}

type byRank struct{ items, ranks []int }

func (s byRank) Len() int           { return len(s.items) }
func (s byRank) Less(i, j int) bool { return s.ranks[i] < s.ranks[j] }
func (s byRank) Swap(i, j int) {
	s.items[i], s.items[j] = s.items[j], s.items[i]
	s.ranks[i], s.ranks[j] = s.ranks[j], s.ranks[i]
}

// bufItems returns the buffer indexes when the popup is shown.
func (m *Model) bufItems() []int {
	v := m.input.Value()
	if m.ask != nil || v != m.bufp.typed || v == m.bufp.hidden {
		return nil
	}
	_, q, ok := bufQuery(v)
	if !ok {
		return nil
	}
	return m.bufMatches(q)
}

func (m *Model) bufSel(n int) int { return max(min(m.bufp.sel, n-1), 0) }

// bufSync runs after the input changed by typing or an insert.
func (m *Model) bufSync() {
	v := m.input.Value()
	m.bufp.typed = v
	if m.bufp.hidden != "" && m.bufp.hidden != v {
		m.bufp.hidden = ""
	}
	if _, q, _ := bufQuery(v); q != m.bufp.query {
		m.bufp.query, m.bufp.sel, m.bufp.off = q, 0, 0
	}
}

// bufOpen is the hotkey: the input becomes "/goto " with the popup open.
func (m *Model) bufOpen() {
	m.input.SetValue("/goto ")
	m.input.CursorEnd()
	m.comp = completion{}
	m.cmdSync()
	m.pathSync()
	m.bufSync()
}

// bufKey handles a key while the popup is shown; false lets the normal
// handling run. Enter turns the line into "/goto N" and lets it submit.
func (m *Model) bufKey(k tea.KeyMsg) bool {
	items := m.bufItems()
	if len(items) == 0 {
		return false
	}
	sel := m.bufSel(len(items))
	switch k.Type {
	case tea.KeyUp, tea.KeyCtrlP, tea.KeyShiftTab, tea.KeyDown, tea.KeyCtrlN, tea.KeyTab:
		d := 1
		if k.Type == tea.KeyUp || k.Type == tea.KeyCtrlP || k.Type == tea.KeyShiftTab {
			d = -1
		}
		m.bufp.sel = (sel + d + len(items)) % len(items)
		m.bufp.off = follow(m.bufp.off, m.bufp.sel, m.layout().buf.rows)
	case tea.KeyEnter:
		m.input.SetValue(fmt.Sprintf("/goto %d", items[sel]+1))
		return false
	case tea.KeyEsc:
		m.bufp.hidden = m.input.Value()
	default:
		return false
	}
	return true
}

// bufGeometry places the popup over the bottom of the timeline, its left
// edge under the typed text when there is room.
func (m *Model) bufGeometry(l layout) bufBox {
	if l.mainH < 3 {
		return bufBox{}
	}
	items := m.bufItems()
	if len(items) == 0 {
		return bufBox{}
	}
	nw := len(strconv.Itoa(len(m.buffers)))
	cw := 0
	for _, i := range items {
		cw = max(cw, 1+nw+1+lipgloss.Width(m.buffers[i].title)+lipgloss.Width(segsText(unreadBadge(m.buffers[i]))))
	}
	w := min(cw+1+2, l.tlW)
	if w < 8 {
		return bufBox{}
	}
	rows := min(len(items), pickerMaxRows, l.mainH-2)
	h := rows + 2
	head, _, _ := bufQuery(m.input.Value())
	x := lipgloss.Width(m.input.Prompt) + head
	x = max(min(l.tlX+x, l.w-w), l.tlX)
	sel := m.bufSel(len(items))
	off := max(min(follow(m.bufp.off, sel, rows), len(items)-rows), 0)
	return bufBox{
		popBox: popBox{ok: true, x: x, y: l.mainY + l.mainH - h, w: w, h: h, rows: rows, off: off},
		items:  items,
	}
}

// bufRows renders the popup, p.h rows of exactly p.w cells:
// " 12 #random   3! ", styled like the sidebar.
func (m *Model) bufRows(p bufBox) []string {
	sel := m.bufSel(len(p.items))
	nw := len(strconv.Itoa(len(m.buffers)))
	return popupFrame(p.popBox, len(p.items), sel, func(idx, cw int) string {
		i := p.items[idx]
		b := m.buffers[i]
		base := lipgloss.NewStyle()
		if idx == sel {
			base = styleSel
		}
		right := unreadBadge(b)
		avail := cw - 1 - nw - 1 - lipgloss.Width(segsText(right))
		left := []seg{
			{fmt.Sprintf(" %*d", nw, i+1), styleDim},
			notifyGap(b),
			{truncate(b.title, max(avail, 1)), m.titleStyle(i)},
		}
		return renderBar(cw, base, left, right)
	})
}

// drawBufPopup overlays the popup on the screen rows.
func (m *Model) drawBufPopup(l layout, rows []string) []string {
	p := l.buf
	if !p.ok {
		return rows
	}
	return overlay(rows, p.x, p.y, p.w, l.w, m.bufRows(p))
}

// bufMouse handles mouse events over the popup: a click goes to the
// buffer, the wheel scrolls.
func (m *Model) bufMouse(l layout, ev tea.MouseMsg) (tea.Cmd, bool) {
	p := l.buf
	if !p.contains(ev.X, ev.Y) {
		return nil, false
	}
	if ev.Action != tea.MouseActionPress {
		return nil, true
	}
	switch ev.Button {
	case tea.MouseButtonWheelUp, tea.MouseButtonWheelDown:
		m.bufp.off, m.bufp.sel = p.wheel(len(p.items), m.bufSel(len(p.items)), ev.Button == tea.MouseButtonWheelUp)
	case tea.MouseButtonLeft:
		if i := p.itemAt(ev.X, ev.Y); i >= 0 {
			m.input.SetValue(fmt.Sprintf("/goto %d", p.items[i]+1))
			return m.submit(), true
		}
	}
	return nil, true
}
