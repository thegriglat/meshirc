package tui

import (
	"fmt"

	tea "github.com/charmbracelet/bubbletea"
)

const (
	wheelLines    = 3 // timeline lines per wheel notch
	wheelSideRows = 1 // sidebar rows per wheel notch
)

// handleMouse: a left click on a sidebar row focuses that buffer, a click on
// a file downloads it (opens it once it is on disk), a click on
// a URL opens it in the browser, a click on
// a pending invite accepts it (on an accepted one, focuses its channel); the
// wheel scrolls the sidebar when the pointer is over it, the timeline
// anywhere else. Hit-testing uses the same layout as View.
func (m *Model) handleMouse(ev tea.MouseMsg) tea.Cmd {
	l := m.layout()
	if cmd, ok := m.bufMouse(l, ev); ok {
		return cmd
	}
	if m.pickerMouse(l, ev) || m.pathMouse(l, ev) || m.cmdMouse(l, ev) || m.belowMouse(l, ev) {
		return nil
	}
	switch ev.Button {
	case tea.MouseButtonWheelUp, tea.MouseButtonWheelDown:
		if ev.Action != tea.MouseActionPress {
			return nil
		}
		up := ev.Button == tea.MouseButtonWheelUp
		if l.inSidebar(ev.X, ev.Y) {
			m.scrollSidebar(l, up)
			return nil
		}
		if l.inMembers(ev.X, ev.Y) {
			m.scrollMembers(l, up)
			return nil
		}
		if up {
			return m.scrollUp(wheelLines)
		}
		m.scrollDown(wheelLines)
		return nil

	case tea.MouseButtonLeft:
		if ev.Action != tea.MouseActionPress {
			return nil
		}
		if i := l.bufferAt(ev.X, ev.Y); i >= 0 {
			m.focus(i)
			return nil
		}
		if cmd, ok := m.clickMember(l, ev.X, ev.Y); ok {
			return cmd
		}
		if l.inTimeline(ev.X, ev.Y) {
			w := m.timelineWindow(l)
			it := w.itemAt(l, ev.Y)
			if it.isBlock() {
				m.clickBlock(w, l, ev.Y, it)
				return nil
			}
			if u := w.urlAt(l, ev.X, ev.Y); u != "" {
				return m.clickURL(u)
			}
			if it != nil && it.kind == itemMsg {
				if ch := chanAt(w.rowAt(l, ev.Y), ev.X-l.tlX); ch != "" {
					return m.clickChan(ch)
				}
			}
			if isInvite(it) {
				if it.accepted {
					ch, _ := inviteChannel(it.msg.Text)
					m.focusName(ch)
					return nil
				}
				return m.acceptInvite(it)
			}
			if it != nil && it.file != nil {
				b := it.fileBuf // a /files row: the file may be of another buffer
				if b == nil {
					b = m.current()
				}
				if it.file.deleted {
					m.addLine(m.current().name, itemError, fmt.Sprintf("file %d was deleted by its author", it.file.num))
					return nil
				}
				return m.clickFile(b, it.file)
			}
		}
	}
	return nil
}

func (m *Model) scrollSidebar(l layout, up bool) {
	if up {
		m.sideOff = max(l.sideOff-wheelSideRows, 0)
	} else {
		m.sideOff = max(min(l.sideOff+wheelSideRows, l.nBuf-l.sideH), 0)
	}
}
