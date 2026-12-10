package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// Navigation: Ctrl+X / Alt+A jump to the next buffer with something new,
// /N and /buffer go to a buffer by number or name, End / Ctrl+End (or a
// click on the badge) return a scrolled-up timeline to the bottom. While
// the timeline is scrolled up, a badge at its bottom right says how much is
// below and how many messages arrived since.

// navState is the navigation state of the model.
type navState struct {
	flash string          // one-off hint in the status bar, cleared by the next key
	below map[*buffer]int // messages that arrived while the buffer was scrolled up
}

// belowBox is the "new below" badge geometry (part of layout).
type belowBox struct {
	popBox
	text  string
	isNew bool
}

// navKey handles the navigation keys; ok means the key was used up.
func (m *Model) navKey(k tea.KeyMsg) (cmd tea.Cmd, ok bool) {
	m.nav.flash = ""
	switch {
	case k.Type == tea.KeyCtrlX,
		k.Type == tea.KeyRunes && k.Alt && len(k.Runes) == 1 && (k.Runes[0] == 'a' || k.Runes[0] == 'A'):
		m.nextActive()
		return nil, true
	case k.Type == tea.KeyCtrlEnd:
		m.toBottom()
		return nil, true
	case k.Type == tea.KeyEnd:
		m.toBottom()
		return nil, false // the input moves its cursor to the end too
	}
	return nil, false
}

// activityRank orders buffers for nextActive: mention or DM, unread
// messages, other new lines.
func activityRank(b *buffer) int {
	switch {
	case b.highlight:
		return 3
	case b.unread > 0:
		return 2
	case b.activity:
		return 1
	}
	return 0
}

// nextActive focuses the next buffer (cyclically after the current one)
// with the highest activity rank.
func (m *Model) nextActive() {
	n := len(m.buffers)
	best, bestRank := -1, 0
	for j := 1; j < n; j++ {
		i := (m.cur + j) % n
		if r := activityRank(m.buffers[i]); r > bestRank {
			best, bestRank = i, r
		}
	}
	if best < 0 {
		m.nav.flash = "no unread buffers"
		return
	}
	m.focus(best)
}

// toBottom scrolls the current timeline to the newest line.
func (m *Model) toBottom() {
	b := m.current()
	b.scroll = 0
	delete(m.nav.below, b)
}

// noteBelow counts a message that arrived below a scrolled-up view (called
// after adjustScroll).
func (m *Model) noteBelow(b *buffer, mine bool) {
	if b.scroll <= 0 {
		delete(m.nav.below, b)
		return
	}
	if mine {
		return
	}
	if m.nav.below == nil {
		m.nav.below = map[*buffer]int{}
	}
	m.nav.below[b]++
}

// leaveBottom is called before scrolling up: a count from an earlier
// scrolled-up period is stale.
func (m *Model) leaveBottom(b *buffer) {
	if b.scroll == 0 {
		delete(m.nav.below, b)
	}
}

// findBuffer resolves a /buffer name: the exact name ("#random", "@id"),
// the channel without '#', the sidebar title, then a unique prefix of
// either; "status" is the status buffer.
func (m *Model) findBuffer(name string) (int, error) {
	q := strings.ToLower(name)
	if q == "status" {
		return 0, nil
	}
	for _, try := range []string{q, "#" + q, "@" + q} {
		for i, b := range m.buffers {
			if strings.ToLower(b.name) == try || strings.ToLower(b.title) == try {
				return i, nil
			}
		}
	}
	found := -1
	for i, b := range m.buffers {
		n, t := strings.ToLower(b.name), strings.ToLower(b.title)
		if b.isStatus() {
			n = "status"
		}
		for _, cand := range []string{n, t, strings.TrimLeft(n, "#@"), strings.TrimLeft(t, "#@")} {
			if strings.HasPrefix(cand, strings.TrimLeft(q, "#@")) {
				if found >= 0 && found != i {
					return -1, fmt.Errorf("/buffer %s: ambiguous", name)
				}
				found = i
			}
		}
	}
	if found < 0 {
		return -1, fmt.Errorf("no buffer %s", name)
	}
	return found, nil
}

// executeBuffer runs /N and /buffer.
func (m *Model) executeBuffer(c Command) tea.Cmd {
	i := c.Num - 1
	if c.Target != "" {
		var err error
		if i, err = m.findBuffer(c.Target); err != nil {
			m.addLine(m.current().name, itemError, err.Error())
			return nil
		}
	} else if i >= len(m.buffers) {
		m.addLine(m.current().name, itemError, fmt.Sprintf("no buffer %d (there are %d)", c.Num, len(m.buffers)))
		return nil
	}
	m.focus(i)
	return nil
}

// belowGeometry places the badge at the bottom right of the timeline while
// the current buffer is scrolled up.
func (m *Model) belowGeometry(l layout) belowBox {
	b := m.current()
	if b.scroll <= 0 || l.mainH < 1 || l.cmd.hint != "" {
		return belowBox{}
	}
	text, isNew := fmt.Sprintf(" %d lines below · End ", b.scroll), false
	if n := m.nav.below[b]; n > 0 {
		text, isNew = fmt.Sprintf(" %d new below · End ", n), true
	}
	w := lipgloss.Width(text)
	if w > l.tlW {
		return belowBox{}
	}
	return belowBox{popBox: popBox{ok: true, x: l.tlX + l.tlW - w, y: l.mainY + l.mainH - 1, w: w, h: 1}, text: text, isNew: isNew}
}

// drawBelow overlays the badge.
func (m *Model) drawBelow(l layout, rows []string) []string {
	p := l.below
	if !p.ok {
		return rows
	}
	st := styleSel.Foreground(colHighlight)
	if p.isNew {
		st = styleBadgeHL
	}
	return overlay(rows, p.x, p.y, p.w, l.w, []string{st.Render(p.text)})
}

// belowMouse: a click on the badge scrolls to the bottom.
func (m *Model) belowMouse(l layout, ev tea.MouseMsg) bool {
	if !l.below.contains(ev.X, ev.Y) || ev.Button != tea.MouseButtonLeft {
		return false
	}
	if ev.Action == tea.MouseActionPress {
		m.toBottom()
	}
	return true
}
