package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/thegriglat/meshirc/internal/chat"
	"github.com/thegriglat/meshirc/internal/model"
)

// deletedText is shown in place of a retracted message. The line stays (with
// author and time) rather than vanishing, so replies around it still make
// sense and everybody sees that something was removed.
const deletedText = "message deleted"

// executeModeration runs /delete and /rekey.
func (m *Model) executeModeration(c Command) tea.Cmd {
	b := m.b
	cur := m.current()
	here := cur.name
	fail := func(err error) tea.Cmd {
		m.addLine(here, itemError, err.Error())
		return nil
	}
	switch c.Kind {
	case CmdDelete:
		if !cur.isChannel() {
			return fail(errors.New("/delete works in a channel buffer"))
		}
		it := cur.ownMessage(c.N)
		if it == nil {
			return fail(errors.New("no message of yours to delete here"))
		}
		id := it.msg.ID
		return m.do(here, func(ctx context.Context) (tea.Msg, error) {
			return nil, b.Delete(ctx, here, id)
		})

	case CmdRekey:
		ch, err := m.targetChannel(c.Channel)
		if err != nil {
			return fail(err)
		}
		nicks := c.Nicks
		return m.do(here, func(ctx context.Context) (tea.Msg, error) {
			res, err := b.Rekey(ctx, ch, nicks)
			if err != nil {
				return nil, err
			}
			return lineMsg{buffer: here, text: rekeySummary(ch, res)}, nil
		})
	}
	return nil
}

func rekeySummary(ch string, res chat.RekeyResult) string {
	var s strings.Builder
	fmt.Fprintf(&s, "new key for %s (epoch %d)", ch, res.Epoch)
	if len(res.Sent) > 0 {
		s.WriteString(" sent to: " + strings.Join(res.Sent, ", "))
	} else {
		s.WriteString(", nobody else has it yet")
	}
	if len(res.Removed) > 0 {
		s.WriteString("; removed: " + strings.Join(res.Removed, ", "))
	}
	if len(res.NoKey) > 0 {
		s.WriteString("; no age key known for " + strings.Join(res.NoKey, ", ") + " (send them a new /invite)")
	}
	return s.String()
}

// ownMessage returns the n-th last own message (1 = last) of the buffer
// that can still be deleted, or nil.
func (b *buffer) ownMessage(n int) *item {
	for i := len(b.items) - 1; i >= 0; i-- {
		it := b.items[i]
		if it.kind != itemMsg || !it.msg.Mine {
			continue
		}
		switch it.msg.Kind {
		case model.KindText, model.KindAction, model.KindFile, model.KindBlock:
		default:
			continue
		}
		if n--; n == 0 {
			return it
		}
	}
	return nil
}

// applyDeleted replaces a retracted message by its placeholder.
func (m *Model) applyDeleted(ev chat.Event) {
	if ev.Msg == nil {
		return
	}
	b := m.fileBuffer(ev.Buffer, false)
	if b == nil {
		return
	}
	// the file keeps its number, but it no longer resolves; /files rows
	// of it now say so
	if e := b.fileMsgs[ev.Msg.ID]; e != nil {
		e.deleted = true
		e.changed()
	}
	// replies quoting it from the cache (it is not shown here) say so too
	for _, it := range b.items {
		if it.kind == itemMsg && it.msg.Reply == ev.Msg.ID && it.msg.Quote != nil {
			q := *it.msg.Quote
			q.Kind, q.Text = model.KindDeleted, ""
			it.msg.Quote = &q
		}
	}
	for _, it := range b.items {
		if it.kind == itemMsg && it.msg.ID == ev.Msg.ID {
			ph := *it.msg
			ph.Kind, ph.Text, ph.File = model.KindDeleted, "", nil
			it.msg = &ph
			it.highlight = false
			it.cache = nil
			it.file = nil
			return
		}
	}
}
