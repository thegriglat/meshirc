package tui

import (
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// Path popup: while a "/share path..." or "/open path" line is typed and
// the cursor is in its last word, the entries of that word's directory
// (one ReadDir, as for Tab completion) float over the timeline, filtered
// by the typed name as a case-insensitive substring: names that start with
// it first, directories first, then by name. Up/Down (Ctrl+P/Ctrl+N)
// select; Tab or Enter put the entry into the word (escaped like Tab
// completion): a directory gets a "/" and the popup lists it, a file
// closes the popup (Enter does not send; the next one does, as does Enter
// on a file name typed in full). Esc closes the
// popup until the input changes; a click inserts, the wheel scrolls.

// pathPopup is the popup state.
type pathPopup struct {
	typed  string // input value after the last typing key or insert: the popup follows typing only
	key    string // input before the cursor that sel belongs to
	sel    int
	off    int
	hidden string // Esc or a file inserted: closed while the input is this
	ctx    pathCtx
	items  []pathItem // matches for typed, read when it was set
}

// pathItem is one popup entry.
type pathItem struct {
	pathEnt
	at int // byte offset of the typed name in name (-1: empty query)
	n  int // its length in bytes
}

// pathBox is the popup geometry (part of layout).
type pathBox struct {
	popBox
	items []pathItem
}

// pathCtx is the path word under the cursor.
type pathCtx struct {
	head  string // input up to the word
	w     word   // the word (before the cursor)
	share bool   // /share (several paths) rather than /open
}

// pathWord returns the path word being typed, if the input is a /share or
// /open line with the cursor in its last word.
func (m *Model) pathWord() (pathCtx, bool) {
	v := []rune(m.input.Value())
	pos := min(m.input.Position(), len(v))
	if strings.ContainsAny(string(v[pos:]), " \t") {
		return pathCtx{}, false
	}
	before := string(v[:pos])
	var cmd string
	for _, c := range []string{"/share ", "/open "} {
		if len(before) >= len(c) && strings.EqualFold(before[:len(c)], c) {
			cmd = c
		}
	}
	if cmd == "" {
		return pathCtx{}, false
	}
	args := before[len(cmd):]
	words, open := scanWords(args, true)
	w := word{start: len(args)}
	if open {
		w = words[len(words)-1]
	} else if len(words) > 0 && cmd == "/open " {
		return pathCtx{}, false // /open takes one argument
	}
	share := cmd == "/share "
	if !share {
		// /open N is a file number; a bare "/open " opens the newest file
		if w.val == "" {
			return pathCtx{}, false
		}
		if _, isNum, _ := fileNum(w.val); isNum {
			return pathCtx{}, false
		}
	} else if w.val == "" && len(words) > 0 {
		return pathCtx{}, false // after a completed path, Enter sends
	}
	return pathCtx{head: before[:len(cmd)+w.start], w: w, share: share}, true
}

// pathMatches lists the entries of value's directory whose name contains
// the typed name (case-insensitive), ranked: prefix matches first, then
// directories first, then by name.
func pathMatches(value string) []pathItem {
	_, ents := listPathDir(value, func(name, base string) bool {
		return strings.Contains(strings.ToLower(name), strings.ToLower(base))
	})
	_, base := splitPathBase(value)
	lb := strings.ToLower(base)
	items := make([]pathItem, 0, len(ents))
	for _, e := range ents {
		it := pathItem{pathEnt: e, at: -1}
		if lb != "" {
			// ToLower may change byte lengths of some runes; only mark
			// the match when it maps back cleanly
			if i := strings.Index(strings.ToLower(e.name), lb); i >= 0 && len(strings.ToLower(e.name)) == len(e.name) {
				it.at, it.n = i, len(lb)
			}
		}
		items = append(items, it)
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		ap := strings.HasPrefix(strings.ToLower(a.name), lb)
		bp := strings.HasPrefix(strings.ToLower(b.name), lb)
		if ap != bp {
			return ap
		}
		if a.dir != b.dir {
			return a.dir
		}
		if la, lb := strings.ToLower(a.name), strings.ToLower(b.name); la != lb {
			return la < lb
		}
		return a.name < b.name
	})
	return items
}

// splitPathBase splits value after its last separator.
func splitPathBase(value string) (dir, base string) {
	for i := len(value) - 1; i >= 0; i-- {
		if isPathSep(value[i]) {
			return value[:i+1], value[i+1:]
		}
	}
	return "", value
}

// pathItems returns the popup entries when the popup is shown.
func (m *Model) pathItems() (pathCtx, []pathItem) {
	v := m.input.Value()
	if m.ask != nil || v != m.pathp.typed || v == m.pathp.hidden {
		return pathCtx{}, nil
	}
	return m.pathp.ctx, m.pathp.items
}

func (m *Model) pathSel(n int) int { return max(min(m.pathp.sel, n-1), 0) }

// pathSync runs after the input changed by typing, completion or insert.
func (m *Model) pathSync() {
	v := []rune(m.input.Value())
	m.pathp.typed = string(v)
	if m.pathp.hidden != "" && m.pathp.hidden != m.pathp.typed {
		m.pathp.hidden = ""
	}
	if k := string(v[:min(m.input.Position(), len(v))]); k != m.pathp.key {
		m.pathp.key, m.pathp.sel, m.pathp.off = k, 0, 0
		m.pathp.ctx, m.pathp.items = pathCtx{}, nil
		if c, ok := m.pathWord(); ok {
			m.pathp.ctx, m.pathp.items = c, pathMatches(c.w.val)
		}
	}
}

// pathKey handles a key while the popup is shown; false lets the normal
// handling run.
func (m *Model) pathKey(k tea.KeyMsg) bool {
	c, items := m.pathItems()
	if len(items) == 0 {
		return false
	}
	sel := m.pathSel(len(items))
	switch k.Type {
	case tea.KeyUp, tea.KeyCtrlP, tea.KeyDown, tea.KeyCtrlN:
		d := 1
		if k.Type == tea.KeyUp || k.Type == tea.KeyCtrlP {
			d = -1
		}
		m.pathp.sel = (sel + d + len(items)) % len(items)
		m.pathp.off = follow(m.pathp.off, m.pathp.sel, m.layout().path.rows)
	case tea.KeyTab, tea.KeyEnter:
		if it := items[sel]; k.Type == tea.KeyEnter && !it.dir && it.value == c.w.val {
			return false // the file is typed in full: Enter sends
		}
		m.pathInsert(c, items[sel])
	case tea.KeyEsc:
		m.pathp.hidden = m.input.Value()
	default:
		return false
	}
	return true
}

// pathInsert puts it into the word under the cursor (replacing the word to
// the end of the input): a directory stays open for the next level, a file
// closes its quote (and gets a space after /share) and closes the popup.
func (m *Model) pathInsert(c pathCtx, it pathItem) {
	s := c.head + quoteArg(it.value, c.w.quote, !it.dir)
	if !it.dir && c.share {
		s += " "
	}
	m.input.SetValue(s)
	m.input.CursorEnd()
	m.comp = completion{}
	m.pathSync()
	if !it.dir {
		m.pathp.hidden = s
	}
}

// pathGeometry places the popup over the bottom of the timeline, its left
// edge under the word when there is room.
func (m *Model) pathGeometry(l layout) pathBox {
	if l.mainH < 3 {
		return pathBox{}
	}
	c, items := m.pathItems()
	if len(items) == 0 {
		return pathBox{}
	}
	nw := 0
	for _, it := range items {
		nw = max(nw, lipgloss.Width(it.name)+boolInt(it.dir))
	}
	w := min(1+nw+1+2, l.tlW)
	if w < 6 {
		return pathBox{}
	}
	rows := min(len(items), pickerMaxRows, l.mainH-2)
	h := rows + 2
	x := lipgloss.Width(m.input.Prompt) + lipgloss.Width(c.head)
	x = max(min(l.tlX+x, l.w-w), l.tlX)
	sel := m.pathSel(len(items))
	off := max(min(follow(m.pathp.off, sel, rows), len(items)-rows), 0)
	return pathBox{
		popBox: popBox{ok: true, x: x, y: l.mainY + l.mainH - h, w: w, h: h, rows: rows, off: off},
		items:  items,
	}
}

// pathRows renders the popup, p.h rows of exactly p.w cells.
func (m *Model) pathRows(p pathBox) []string {
	sel := m.pathSel(len(p.items))
	return popupFrame(p.popBox, len(p.items), sel, func(idx, cw int) string {
		it := p.items[idx]
		base := lipgloss.NewStyle()
		if idx == sel {
			base = styleSel
		}
		st := styleText
		if it.dir {
			st = styleAccent
		}
		name := it.name
		suffix := ""
		if it.dir {
			suffix = "/"
		}
		var left []seg
		if it.at >= 0 && lipgloss.Width(name+suffix) <= cw-1 {
			left = []seg{{" " + name[:it.at], st}, {name[it.at : it.at+it.n], styleHighlight},
				{name[it.at+it.n:] + suffix, st}}
		} else {
			left = []seg{{" " + name + suffix, st}}
		}
		return renderBar(cw, base, left, nil)
	})
}

// drawPathPopup overlays the popup on the screen rows.
func (m *Model) drawPathPopup(l layout, rows []string) []string {
	p := l.path
	if !p.ok {
		return rows
	}
	return overlay(rows, p.x, p.y, p.w, l.w, m.pathRows(p))
}

// pathMouse handles mouse events over the popup: a click inserts the
// entry, the wheel scrolls.
func (m *Model) pathMouse(l layout, ev tea.MouseMsg) bool {
	p := l.path
	if !p.contains(ev.X, ev.Y) {
		return false
	}
	if ev.Action != tea.MouseActionPress {
		return true
	}
	switch ev.Button {
	case tea.MouseButtonWheelUp, tea.MouseButtonWheelDown:
		m.pathp.off, m.pathp.sel = p.wheel(len(p.items), m.pathSel(len(p.items)), ev.Button == tea.MouseButtonWheelUp)
	case tea.MouseButtonLeft:
		if i := p.itemAt(ev.X, ev.Y); i >= 0 {
			m.pathInsert(m.pathp.ctx, p.items[i])
		}
	}
	return true
}
