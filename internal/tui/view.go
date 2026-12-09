package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// View implements tea.Model.
func (m *Model) View() string {
	if m.quitting || m.width <= 0 || m.height <= 0 {
		return ""
	}
	var rows []string
	if th := m.timelineHeight(); th > 0 {
		rows = append(rows, m.mainRows(th)...)
	}
	if m.height >= 2 {
		rows = append(rows, m.statusBar())
	}
	rows = append(rows, fit(m.input.View(), m.width))
	return strings.Join(rows, "\n")
}

// mainRows renders sidebar + timeline, exactly th rows.
func (m *Model) mainRows(th int) []string {
	b := m.current()
	tw, sw := m.timelineWidth(), m.sidebarWidth()
	lines := m.bufferLines(b)
	m.clampScroll(b)
	end := len(lines) - b.scroll
	start := max(end-th, 0)
	vis := lines[start:end]

	side := m.sidebarRows(th, sw)
	rows := make([]string, th)
	pad := th - len(vis)
	for i := range rows {
		tl := ""
		if i >= pad {
			tl = vis[i-pad]
		}
		tl = fit(tl, tw)
		if sw > 0 {
			rows[i] = fit(side[i], sw) + styleSep.Render("│") + tl
		} else {
			rows[i] = tl
		}
	}
	return rows
}

func (m *Model) sidebarRows(th, sw int) []string {
	rows := make([]string, th)
	if sw <= 0 {
		return rows
	}
	// keep the current buffer visible when the list is taller than the pane
	off := 0
	if m.cur >= th {
		off = m.cur - th + 1
	}
	for i := 0; i < th && off+i < len(m.buffers); i++ {
		idx := off + i
		b := m.buffers[idx]
		num := " "
		if idx < 9 {
			num = fmt.Sprint(idx + 1)
		}
		label := num + " " + b.title
		suffix := ""
		switch {
		case b.unread > 0:
			suffix = fmt.Sprintf(" %d", b.unread)
		case b.activity:
			suffix = " ·"
		}
		if b.highlight {
			suffix += "!"
		}
		label = truncate(label, sw-lipgloss.Width(suffix)) + suffix
		label = fit(label, sw)
		switch {
		case idx == m.cur:
			label = styleCurBuf.Render(label)
		case b.highlight:
			label = styleHLBuf.Render(label)
		case b.unread > 0:
			label = styleUnreadBuf.Render(label)
		case b.activity:
			label = styleActBuf.Render(label)
		default:
			label = styleDim.Render(label)
		}
		rows[i] = label
	}
	return rows
}

func (m *Model) statusBar() string {
	b := m.current()
	parts := []string{" " + b.title}
	if b.isChannel() {
		parts = append(parts, fmt.Sprintf("%d in channel", m.peers[b.name]))
	}
	parts = append(parts, fmt.Sprintf("%d peers", m.peers[""]))
	parts = append(parts, displayNick(m.nick, m.selfID))
	if b.scroll > 0 {
		parts = append(parts, fmt.Sprintf("-- scrolled %d --", b.scroll))
	}
	if b.loadingOlder {
		parts = append(parts, "loading history…")
	}
	return styleBar.Render(fit(strings.Join(parts, " │ "), m.width))
}

// truncate cuts plain text s to at most w cells.
func truncate(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= w {
		return s
	}
	r := []rune(s)
	for len(r) > 0 && lipgloss.Width(string(r))+1 > w {
		r = r[:len(r)-1]
	}
	return string(r) + "…"
}

// fit truncates (ANSI-aware) and pads s to exactly w cells.
func fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if lipgloss.Width(s) > w {
		s = lipgloss.NewStyle().MaxWidth(w).Render(s)
	}
	if n := lipgloss.Width(s); n < w {
		s += strings.Repeat(" ", w-n)
	}
	return s
}
