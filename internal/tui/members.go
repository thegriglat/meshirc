package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/thegriglat/meshirc/internal/chat"
	"github.com/thegriglat/meshirc/internal/model"
)

// Member list: a panel on the right of the timeline in channel buffers.
// Online members (in the channel's topic right now) come first with a "*"
// marker ("~" and dimmed when away), then the ones known from messages,
// dimmed and unmarked. F2 or /members
// toggles it; it hides itself below membersMinTerm columns. A click on a
// member opens a DM with them, the wheel scrolls the list.

const (
	membersMinTerm = 90 // hide the panel on narrower terminals
	membersMinW    = 16 // panel width incl. its separator column
	membersMaxW    = 20
	memberPrefix   = 4 // separator, space, marker, space
)

// memberPanel is the state of the member list.
type memberPanel struct {
	hidden bool // turned off with F2 / /members
	off    int  // first member shown (clamped against the layout)
	lists  map[string][]chat.Member
}

// membersMsg carries a Members result.
type membersMsg struct {
	buffer string
	list   []chat.Member
}

func (p *memberPanel) has(buf, id string) bool {
	for _, mb := range p.lists[buf] {
		if mb.ID == id {
			return true
		}
	}
	return false
}

// membersCmd fetches the member list of a channel (store I/O: off the UI
// thread).
func (m *Model) membersCmd(buf string) tea.Cmd {
	b := m.b
	return func() tea.Msg { return membersMsg{buffer: buf, list: b.Members(buf)} }
}

func (m *Model) applyMembers(msg membersMsg) {
	if m.mem.lists == nil {
		m.mem.lists = map[string][]chat.Member{}
	}
	m.mem.lists[msg.buffer] = msg.list
}

// membersWidth is the panel width (incl. the separator column) for the
// current buffer, 0 when hidden.
func (m *Model) membersWidth(mainH int) int {
	b := m.current()
	if m.mem.hidden || !b.isChannel() || m.width < membersMinTerm || mainH <= 0 {
		return 0
	}
	w := membersMinW
	for _, mb := range m.mem.lists[b.name] {
		w = max(w, memberPrefix+lipgloss.Width(memberName(mb))+1)
	}
	return min(w, membersMaxW)
}

func memberName(mb chat.Member) string { return displayNick(mb.Nick, mb.ID) }

// toggleMembers shows or hides the panel (F2, /members).
func (m *Model) toggleMembers() tea.Cmd {
	m.mem.hidden = !m.mem.hidden
	b := m.current()
	if m.mem.hidden {
		return nil
	}
	switch {
	case !b.isChannel():
		m.addLine(b.name, itemNotice, "the member list is shown in channel buffers")
	case m.width < membersMinTerm:
		m.addLine(b.name, itemNotice, fmt.Sprintf("the member list needs a terminal at least %d columns wide", membersMinTerm))
	default:
		return m.membersCmd(b.name)
	}
	return nil
}

// memberOff clamps the panel scroll for l: rows below the title row.
func (m *Model) memberOff(l layout) int {
	n := len(m.mem.lists[m.current().name])
	return max(min(m.mem.off, n-(l.mainH-1)), 0)
}

func (l layout) inMembers(x, y int) bool { return l.memW > 0 && x >= l.memX && x < l.w && l.inMain(y) }

// memberAt returns the member drawn at (x, y), or false.
func (m *Model) memberAt(l layout, x, y int) (chat.Member, bool) {
	if !l.inMembers(x, y) || x == l.memX {
		return chat.Member{}, false
	}
	r := y - l.mainY
	if r == 0 {
		return chat.Member{}, false
	}
	list := m.mem.lists[m.current().name]
	if i := m.memberOff(l) + r - 1; i < len(list) {
		return list[i], true
	}
	return chat.Member{}, false
}

// clickMember opens a DM with the clicked member. ok reports whether the
// click was on the panel at all.
func (m *Model) clickMember(l layout, x, y int) (cmd tea.Cmd, ok bool) {
	if !l.inMembers(x, y) {
		return nil, false
	}
	mb, hit := m.memberAt(l, x, y)
	if !hit || mb.Self {
		return nil, true
	}
	buf := model.DMBuffer(mb.ID)
	b, created := m.ensure(buf)
	if mb.Nick != "" {
		b.title = dmTitle(mb.Nick, mb.ID)
	}
	m.focusName(buf)
	if created {
		return m.historyCmd(buf, model.Cursor{}), true
	}
	return nil, true
}

func (m *Model) scrollMembers(l layout, up bool) {
	off := m.memberOff(l)
	if up {
		m.mem.off = max(off-wheelSideRows, 0)
	} else {
		m.mem.off = off + wheelSideRows
		m.mem.off = m.memberOff(l)
	}
}

// memberRows renders the panel: l.mainH rows of exactly l.memW cells, a
// separator column, the title row, then the members.
func (m *Model) memberRows(l layout) []string {
	rows := make([]string, l.mainH)
	if l.memW <= 0 {
		return rows
	}
	cw := l.memW - 1
	sep := styleSep.Render(colSep)
	list := m.mem.lists[m.current().name]
	off := m.memberOff(l)
	for i := range rows {
		var cell string
		switch {
		case i == 0:
			cell = styleDim.Bold(true).Render(truncate(fmt.Sprintf(" members (%d)", len(list)), cw))
		case off+i-1 < len(list):
			mb := list[off+i-1]
			_, away := m.b.PeerAway(mb.ID) // memory only, never blocks
			cell = memberCell(mb, away, cw)
		}
		rows[i] = sep + fit(cell, cw)
	}
	return rows
}

// memberCell renders " * nick·abcd" (online, nick colour), " ~ nick·abcd"
// (online and away, dimmed) or "   nick·abcd" (offline, dimmed) in w cells.
func memberCell(mb chat.Member, away bool, w int) string {
	name := truncate(memberName(mb), max(w-memberPrefix+1, 1))
	if !mb.Online {
		return styleDim.Render("   " + name)
	}
	if away {
		return styleDim.Render(" ~ " + name)
	}
	nick, suffix := name, ""
	if i := strings.LastIndex(name, "·"); i > 0 {
		nick, suffix = name[:i], name[i:]
	}
	ns := lipgloss.NewStyle().Foreground(nickColor(mb.ID, mb.Nick))
	if mb.Self {
		ns = ns.Bold(true)
	}
	return " " + lipgloss.NewStyle().Foreground(colOnline).Render("*") + " " + ns.Render(nick) + styleDim.Render(suffix)
}
