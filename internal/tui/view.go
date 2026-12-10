package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/thegriglat/meshirc/internal/chat"
)

// View implements tea.Model.
func (m *Model) View() string {
	if m.quitting || m.width <= 0 || m.height <= 0 {
		return ""
	}
	l := m.layout()
	rows := make([]string, 0, l.h)
	if l.headerY >= 0 {
		rows = append(rows, m.headerBar(l))
	}
	if l.mainH > 0 {
		rows = append(rows, m.mainRows(l)...)
	}
	rows = m.drawBelow(l, rows)
	rows = m.drawPicker(l, rows)
	rows = m.drawCmdPopup(l, rows)
	rows = m.drawPathPopup(l, rows)
	rows = m.drawBufPopup(l, rows)
	side := m.sidebarRows(l)
	bottom := func(y int, s string) string { // sidebar │ s, below the timeline
		if l.sideW == 0 {
			return fit(s, l.w)
		}
		return side[y-l.mainY] + styleSep.Render(colSep) + " " + fit(s, l.bottomW())
	}
	bw := l.w
	if l.sideW > 0 {
		bw = l.bottomW()
	}
	if m.ask != nil {
		rows = append(rows, bottom(l.inputY, styleHighlight.Render(truncate(m.ask.prompt, bw))))
	} else {
		m.input.Placeholder = m.placeholder()
		rows = append(rows, bottom(l.inputY, m.input.View()))
	}
	if l.statusY >= 0 {
		rows = append(rows, bottom(l.statusY, m.statusBar(bw)))
	}
	return strings.Join(rows, "\n")
}

// mainRows renders sidebar │ timeline, exactly l.mainH rows (the sidebar
// goes on below them, next to the input and status rows).
func (m *Model) mainRows(l layout) []string {
	win := m.timelineWindow(l)
	side := m.sidebarRows(l)
	mem := m.memberRows(l)
	sep := styleSep.Render(colSep) + " "
	rows := make([]string, l.mainH)
	for i := range rows {
		tl := ""
		if i >= win.pad {
			tl = win.lines[win.start+i-win.pad]
		}
		tl = fit(tl, l.tlW)
		if l.sideW > 0 {
			tl = side[i] + sep + tl
		}
		rows[i] = tl + mem[i]
	}
	return rows
}

// sidebarRows renders the buffer list, l.sideH rows of exactly l.sideW
// cells: "▌1 #chan      3 ", the current buffer on a highlighted
// background, unread counts as a badge (orange with "!" on a mention or DM).
func (m *Model) sidebarRows(l layout) []string {
	rows := make([]string, max(l.sideH, l.mainH))
	if l.sideW <= 0 {
		return rows
	}
	blank := strings.Repeat(" ", l.sideW)
	for i := range rows {
		idx := l.sideOff + i
		if idx >= len(m.buffers) {
			rows[i] = blank
			continue
		}
		b := m.buffers[idx]
		base := lipgloss.NewStyle()
		marker := " "
		if idx == m.cur {
			base, marker = styleSel, "▌"
		}
		num := " "
		if idx < 9 {
			num = fmt.Sprint(idx + 1)
		}
		right := unreadBadge(b)
		if !b.isStatus() {
			// fixed column at the right edge (blank for DMs, so badges
			// line up); the badge sits left of it
			tag := seg{"     ", styleDim}
			switch {
			case b.public:
				tag = seg{" pub ", styleTagPub}
			case b.isChannel():
				tag = seg{" hid ", styleDim}
			}
			if len(right) > 0 {
				right = right[:len(right)-1]
			}
			right = append(right, tag)
		}
		avail := l.sideW - sidebarPrefix - lipgloss.Width(segsText(right))
		left := []seg{
			{marker, styleMarker},
			{num, styleDim},
			notifyGap(b),
			{truncate(b.title, max(avail, 1)), m.titleStyle(idx)},
		}
		rows[i] = renderBar(l.sideW, base, left, right)
	}
	return rows
}

// unreadBadge is the unread count of b as the sidebar shows it, with a
// trailing blank: " 3 ", orange " 3! " on a mention or DM; nil when none.
func unreadBadge(b *buffer) []seg {
	if b.unread <= 0 {
		return nil
	}
	badge, bs := fmt.Sprintf(" %d ", b.unread), styleBadge
	if b.highlight {
		badge, bs = fmt.Sprintf(" %d! ", b.unread), styleBadgeHL
	}
	return []seg{{badge, bs}, {" ", lipgloss.NewStyle()}}
}

// titleStyle is the sidebar style of buffer idx's title: bold when current,
// faint when muted, orange on a mention or DM, bright when unread.
func (m *Model) titleStyle(idx int) lipgloss.Style {
	b, title := m.buffers[idx], lipgloss.NewStyle()
	switch {
	case idx == m.cur:
		return title.Bold(true)
	case b.notifyLevel() == chat.NotifyNone:
		return title.Foreground(colFaint)
	case b.highlight:
		return title.Foreground(colHighlight).Bold(true)
	case b.unread > 0:
		return title.Foreground(colText).Bold(true)
	case b.activity:
		return title.Foreground(colText)
	}
	return title.Foreground(colDim)
}

func segsText(ss []seg) string {
	var sb strings.Builder
	for _, s := range ss {
		sb.WriteString(s.s)
	}
	return sb.String()
}

// headerBar is the top row: the app name above the sidebar, then the
// current buffer's title and a short description.
func (m *Model) headerBar(l layout) string {
	b := m.current()
	var left []seg
	if l.sideW > 0 {
		left = append(left, seg{fit(" meshirc", l.sideW), styleAccent}, seg{colSep, styleSep.Foreground(colFaint)})
	}
	left = append(left, seg{" " + b.title, lipgloss.NewStyle().Bold(true).Foreground(colText)})
	info := m.headerInfo(b)
	left = append(left, topicSeg(b, l.w-lipgloss.Width(segsText(left))-lipgloss.Width(segsText(info))-2)...)
	left = append(left, seg{"  ", styleDim})
	left = append(left, info...)
	return renderBar(l.w, styleBar, left, nil)
}

// statusBar is the row under the input, w cells wide: own nick, peers,
// activity of hidden buffers and the scroll state.
func (m *Model) statusBar(w int) string {
	b := m.current()
	l := m.layout()
	left := []seg{
		{" " + displayNick(m.nick, m.selfID), lipgloss.NewStyle().Foreground(nickColor(m.selfID, m.nick)).Bold(true)},
	}
	left = append(left, m.netSegs()...)
	if m.misc.away != "" {
		left = append(left, seg{"  away", styleDim})
	}
	if l.sideW == 0 {
		left = append(left, seg{fmt.Sprintf("  [%d] %s", m.cur+1, b.title), lipgloss.NewStyle().Bold(true)})
	}
	if act := m.activityList(l); act != "" {
		left = append(left, seg{"  act: " + act, lipgloss.NewStyle().Foreground(colHighlight)})
	}
	var right []seg
	if b.loadingOlder {
		right = append(right, seg{"loading history... ", styleDim})
	}
	if m.nav.flash != "" {
		right = append(right, seg{m.nav.flash + " ", styleDim})
	}
	return renderBar(w, styleBar, left, right)
}

// activityList names buffers with unread messages that are not visible in
// the sidebar (all of them when it is hidden): "3,5!".
func (m *Model) activityList(l layout) string {
	var out []string
	for i, b := range m.buffers {
		if i == m.cur || b.unread == 0 {
			continue
		}
		if l.sideW > 0 && i >= l.sideOff && i < l.sideOff+l.sideH {
			continue
		}
		s := fmt.Sprint(i + 1)
		if b.highlight {
			s += "!"
		}
		out = append(out, s)
	}
	return strings.Join(out, ",")
}

func (m *Model) placeholder() string {
	b := m.current()
	if b.isStatus() {
		return "/join #chan to start, /help for commands"
	}
	return "message " + b.title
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
