package chat

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/thegriglat/meshirc/internal/mlog"
	"github.com/thegriglat/meshirc/internal/model"
)

// MaxTopicLen is the maximum length of a channel topic in bytes. Longer
// topic entries from others are ignored.
const MaxTopicLen = 512

// validTopic checks a topic text ("" = cleared).
func validTopic(text string) bool {
	return len(text) <= MaxTopicLen && utf8.ValidString(text)
}

// SetTopic implements Backend.
func (c *Client) SetTopic(ctx context.Context, channel, text string) error {
	text = strings.TrimSpace(text)
	if len(text) > MaxTopicLen {
		return fmt.Errorf("topic too long (%d > %d bytes)", len(text), MaxTopicLen)
	}
	if !utf8.ValidString(text) {
		return errors.New("topic is not valid UTF-8")
	}
	if c.isClosed() {
		return ErrClosed
	}
	ch := c.channel(channel)
	if ch == nil {
		return fmt.Errorf("not in %s", channel)
	}
	if lo := ch.lockedOut(); lo != 0 {
		return ch.errLockedOut(lo)
	}
	body := c.body(model.KindTopic, text)
	_, err := ch.sendWith(ctx, body, ch.current(), func(e *mlog.Entry) {
		ch.noteTopic(ch.message(e, body))
	})
	return err
}

// Topic implements Backend.
func (c *Client) Topic(channel string) (model.Message, bool) {
	ch := c.channel(channel)
	if ch == nil {
		return model.Message{}, false
	}
	ch.subjMu.Lock()
	defer ch.subjMu.Unlock()
	if ch.subj == nil {
		return model.Message{}, false
	}
	return *ch.subj, true
}

// Query implements Backend.
func (c *Client) Query(target string) (string, error) {
	p, err := c.resolvePeer(target)
	if err != nil {
		return "", err
	}
	c.openDM(p.String())
	return model.DMBuffer(p.String()), nil
}

// loadTopic reads the cached topic at join.
func (ch *channel) loadTopic() {
	m, ok, err := ch.c.st.Topic(ch.name)
	if err != nil {
		ch.c.logf("chat: %s: load topic: %v", ch.name, err)
	}
	if !ok {
		return
	}
	m.Mine = m.Author == ch.c.selfStr
	ch.subjMu.Lock()
	ch.subj = &m
	ch.subjMu.Unlock()
}

// noteTopic makes the topic message m current if it is newer than the
// current one, and tells the UI. Entries arrive in any order (live, history
// catch-up), so the store decides by model.Cursor.
func (ch *channel) noteTopic(m model.Message) {
	ch.subjMu.Lock()
	changed, err := ch.c.st.SetTopic(m)
	if err != nil {
		ch.subjMu.Unlock()
		ch.c.logf("chat: %s: store topic: %v", ch.name, err)
		return
	}
	if changed {
		m.File = nil
		ch.subj = &m
	}
	ch.subjMu.Unlock()
	if changed && ch.ctx.Err() == nil {
		ev := m
		ch.c.emit(Event{Type: EvTopic, Buffer: ch.name, Msg: &ev})
	}
}

// topicRetracted recomputes the topic after a topic entry was retracted by
// its author: the previous one (if any) is current again.
func (ch *channel) topicRetracted() {
	ch.subjMu.Lock()
	m, ok, err := ch.c.st.RecomputeTopic(ch.name)
	if err != nil {
		ch.subjMu.Unlock()
		ch.c.logf("chat: %s: recompute topic: %v", ch.name, err)
		return
	}
	if !ok {
		// nothing left: no topic at all
		m = model.Message{Buffer: ch.name, Kind: model.KindTopic}
		ch.subj = nil
	} else {
		m.Mine = m.Author == ch.c.selfStr
		ch.subj = &m
	}
	ch.subjMu.Unlock()
	ev := m
	ch.c.emit(Event{Type: EvTopic, Buffer: ch.name, Msg: &ev})
}
