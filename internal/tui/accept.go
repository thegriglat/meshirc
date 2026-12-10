package tui

import (
	"context"
	"errors"
	"fmt"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/thegriglat/meshirc/internal/model"
)

// acceptedMsg reports a successful JoinLink for an invite item.
type acceptedMsg struct {
	it      *item
	channel string
}

// isInvite reports whether it is an incoming invite that /accept can use.
func isInvite(it *item) bool {
	if it == nil || it.kind != itemMsg || it.msg == nil || it.msg.Kind != model.KindInvite || it.msg.Mine {
		return false
	}
	_, ok := inviteChannel(it.msg.Text)
	return ok
}

// lastInvite returns the newest pending invite in b, optionally to channel
// ch ("" = any).
func lastInvite(b *buffer, ch string) *item {
	for i := len(b.items) - 1; i >= 0; i-- {
		it := b.items[i]
		if !isInvite(it) || it.accepted {
			continue
		}
		if c, _ := inviteChannel(it.msg.Text); ch == "" || c == ch {
			return it
		}
	}
	return nil
}

// findInvite picks the invite /accept [ch] means: without ch the newest
// pending one in the current buffer, else the newest anywhere; with ch the
// newest pending invite to ch anywhere.
func (m *Model) findInvite(ch string) (*item, error) {
	if ch == "" {
		if it := lastInvite(m.current(), ""); it != nil {
			return it, nil
		}
	}
	var best *item
	for _, b := range m.buffers {
		if it := lastInvite(b, ch); it != nil && (best == nil || it.ts.After(best.ts)) {
			best = it
		}
	}
	if best != nil {
		return best, nil
	}
	if ch != "" {
		return nil, fmt.Errorf("no pending invite to %s", ch)
	}
	return nil, errors.New("no pending invites to accept")
}

// acceptInvite joins the channel of invite it and focuses it on success.
func (m *Model) acceptInvite(it *item) tea.Cmd {
	ch, _ := inviteChannel(it.msg.Text)
	link := it.msg.Text
	m.pendingSwitch[ch] = true
	b := m.b
	here := m.current().name
	return m.do(here, func(ctx context.Context) (tea.Msg, error) {
		if err := b.JoinLink(ctx, link); err != nil {
			return nil, fmt.Errorf("accept invite to %s: %w", ch, err)
		}
		return acceptedMsg{it: it, channel: ch}, nil
	})
}

func (m *Model) applyAccepted(msg acceptedMsg) tea.Cmd {
	msg.it.accepted = true
	msg.it.cache = nil
	delete(m.pendingSwitch, msg.channel)
	_, cmd := m.Update(openMsg{buffer: msg.channel, focus: true})
	return cmd
}

// inviteNotice is the line shown in the current buffer when an invite
// arrives in a DM buffer that is not being looked at.
func inviteNotice(msg model.Message) string {
	ch, _ := inviteChannel(msg.Text)
	return displayNick(msg.Nick, msg.Author) + " invites you to " + ch + " - type /accept"
}
