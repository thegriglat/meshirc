package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/thegriglat/meshirc/internal/model"
)

// replyCmd runs /reply nick[~N] text: answers the newest (N-th newest)
// message of nick in the current channel.
func (h *headless) replyCmd(ctx context.Context, target, text string) error {
	if !strings.HasPrefix(h.cur, "#") {
		return fmt.Errorf("/reply works in a channel buffer")
	}
	msgs, err := h.c.History(h.cur, 500, model.Cursor{})
	if err != nil {
		return err
	}
	find := func(nick string, n int) string {
		for i := len(msgs) - 1; i >= 0; i-- {
			m := &msgs[i]
			switch m.Kind {
			case model.KindText, model.KindAction, model.KindBlock, model.KindFile:
			default:
				continue
			}
			if !strings.EqualFold(m.Nick, nick) && !strings.EqualFold(who(m), nick) {
				continue
			}
			if n--; n == 0 {
				return m.ID
			}
		}
		return ""
	}
	id := find(target, 1)
	if i := strings.LastIndexByte(target, '~'); id == "" && i > 0 {
		if n, err := strconv.Atoi(target[i+1:]); err == nil && n >= 1 {
			id = find(target[:i], n)
		}
	}
	if id == "" {
		return fmt.Errorf("no message of %s here to reply to", target)
	}
	return h.c.Reply(ctx, h.cur, id, text)
}

// quoteLine is the QUOTE line printed before a reply: what it answers
// ("?" when that message is not cached).
func quoteLine(buf string, m *model.Message) string {
	q := m.Quote
	if q == nil {
		return fmt.Sprintf("QUOTE %s ?: ", buf)
	}
	qm := &model.Message{Nick: q.Nick, Author: q.Author}
	text := q.Text
	switch q.Kind {
	case model.KindDeleted:
		text = "(deleted)"
	case model.KindFile:
		text = "[file]"
	}
	return fmt.Sprintf("QUOTE %s %s: %s", buf, who(qm), escape(text))
}
