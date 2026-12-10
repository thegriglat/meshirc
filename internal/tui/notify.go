package tui

import (
	"github.com/charmbracelet/lipgloss"

	"github.com/thegriglat/meshirc/internal/chat"
)

// notifyLevel is the buffer's notify level (/notify): NotifyAll counts
// every message as unread; NotifyMentions only mentions and DMs, other
// messages just mark activity; NotifyNone neither: such a buffer never asks
// for attention and must be skipped by "go to the next unread buffer".
func (b *buffer) notifyLevel() chat.NotifyLevel {
	if b.notify == "" {
		return chat.NotifyAll
	}
	return b.notify
}

// countMessage updates the unread state of b (not the current buffer) for
// a new message item, according to its notify level.
func (m *Model) countMessage(b *buffer, it *item) {
	switch b.notifyLevel() {
	case chat.NotifyNone:
		return
	case chat.NotifyMentions:
		if !it.highlight && !b.isDM() {
			b.activity = true
			return
		}
	}
	b.unread++
	if it.highlight || b.isDM() {
		b.highlight = true
	}
}

// notifyGap is the sidebar cell between the buffer number and its title:
// a dim "~" for mentions only, "-" for none, blank otherwise.
func notifyGap(b *buffer) seg {
	switch b.notifyLevel() {
	case chat.NotifyMentions:
		return seg{"~", styleDim}
	case chat.NotifyNone:
		return seg{"-", styleDim}
	}
	return seg{" ", lipgloss.NewStyle()}
}
