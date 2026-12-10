package tui

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/thegriglat/meshirc/internal/model"
)

// Replies (/reply): a reply is an ordinary message carrying the ID of the
// message it answers. The timeline shows one dim row above it, in the body
// column: "↳ nick: start of the answered text…". Nothing else changes: no
// threads, no counters, no jumping around.

const quoteMark = "↳ "

// replyTarget finds the message /reply answers: the newest one of nick
// ("nick" or "nick·abcd", any case) in b; "nick~N" picks the N-th newest
// one. Only messages that were sent over the network qualify.
func (b *buffer) replyTarget(who string) *item {
	if it := b.lastFrom(who, 1); it != nil {
		return it
	}
	if i := strings.LastIndexByte(who, '~'); i > 0 {
		if n, err := strconv.Atoi(who[i+1:]); err == nil && n >= 1 {
			return b.lastFrom(who[:i], n)
		}
	}
	return nil
}

// lastFrom returns the n-th newest message of nick in b, or nil.
func (b *buffer) lastFrom(nick string, n int) *item {
	for i := len(b.items) - 1; i >= 0; i-- {
		it := b.items[i]
		if it.kind != itemMsg || it.msg.ID == "" {
			continue
		}
		m := it.msg
		switch m.Kind {
		case model.KindText, model.KindAction, model.KindBlock, model.KindFile:
		default:
			continue
		}
		if !strings.EqualFold(sanitize(m.Nick), nick) && !strings.EqualFold(displayNick(m.Nick, m.Author), nick) {
			continue
		}
		if n--; n == 0 {
			return it
		}
	}
	return nil
}

// executeReply runs /reply.
func (m *Model) executeReply(c Command) tea.Cmd {
	cur := m.current()
	here := cur.name
	if !cur.isChannel() {
		m.addLine(here, itemError, errors.New("/reply works in a channel buffer").Error())
		return nil
	}
	it := cur.replyTarget(c.Target)
	if it == nil {
		m.addLine(here, itemError, fmt.Sprintf("no message of %s here to reply to", c.Target))
		return nil
	}
	b, id, text := m.b, it.msg.ID, c.Text
	return m.do(here, func(ctx context.Context) (tea.Msg, error) {
		return nil, b.Reply(ctx, here, id, text)
	})
}

// quoteOf is what the reply it shows of the message it answers: the line
// of that message if b has it (so it follows deletion and arrives late),
// else the quote cached with the reply; nil if neither is known.
func (b *buffer) quoteOf(it *item) *model.Quote {
	if t := b.ids[it.msg.Reply]; t != nil {
		return &model.Quote{Author: t.msg.Author, Nick: t.msg.Nick, Kind: t.msg.Kind, Text: t.msg.Text}
	}
	return it.msg.Quote
}

// quoteText is the one-line summary of q.
func quoteText(q *model.Quote) string {
	if q == nil {
		return quoteMark + "earlier message"
	}
	nick := sanitize(q.Nick)
	if nick == "" {
		nick = "?"
	}
	var text string
	switch q.Kind {
	case model.KindDeleted:
		return quoteMark + nick + ": " + deletedText
	case model.KindAction:
		return quoteMark + "* " + nick + " " + sanitize(q.Text)
	case model.KindFile:
		text = "[file]"
	case model.KindBlock:
		for _, l := range strings.Split(q.Text, "\n") {
			if l = strings.TrimSpace(l); l != "" {
				text = l
				break
			}
		}
	default:
		text = sanitize(q.Text)
	}
	return quoteMark + nick + ": " + strings.Join(strings.Fields(text), " ")
}

// quoteRow is the dim row drawn above reply it at width w: in the body
// column when rows are aligned, else slightly indented.
func (b *buffer) quoteRow(it *item, w int) string {
	q := quoteText(b.quoteOf(it))
	if w >= alignMinW {
		return strings.Repeat(" ", bodyCol-2) + styleSep.Render(colSep) + " " + styleDim.Render(truncate(q, w-bodyCol))
	}
	return "  " + styleDim.Render(truncate(q, w-2))
}
