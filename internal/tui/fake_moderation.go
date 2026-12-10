package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/thegriglat/meshirc/internal/chat"
	"github.com/thegriglat/meshirc/internal/model"
)

// Delete implements chat.Backend: replaces an own message with a deleted
// placeholder and emits EvDeleted.
func (f *FakeBackend) Delete(ctx context.Context, buffer, msgID string) error {
	f.mu.Lock()
	f.record("Delete %s %s", buffer, msgID)
	var ph *model.Message
	for i, m := range f.msgs[buffer] {
		if m.ID != msgID || m.Kind == model.KindDeleted {
			continue
		}
		if !m.Mine {
			f.mu.Unlock()
			return errors.New("you can only delete your own messages")
		}
		m.Kind, m.Text, m.File = model.KindDeleted, "", nil
		f.msgs[buffer][i] = m
		ph = &m
		break
	}
	f.mu.Unlock()
	if ph == nil {
		return fmt.Errorf("no such message in %s", buffer)
	}
	f.emit(chat.Event{Type: chat.EvDeleted, Buffer: buffer, Msg: ph})
	return nil
}

// Rekey implements chat.Backend: pretends the channel members (minus
// exclude) got a new key.
func (f *FakeBackend) Rekey(ctx context.Context, channel string, exclude []string) (chat.RekeyResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("Rekey %s %s", channel, strings.Join(exclude, " "))
	ch, ok := f.channels[channel]
	if !ok {
		return chat.RekeyResult{}, fmt.Errorf("not in %s", channel)
	}
	if ch.Secret == "" {
		return chat.RekeyResult{}, errors.New("a public channel has no key to rotate")
	}
	ex := map[string]bool{}
	for _, x := range exclude {
		ex[strings.ToLower(x)] = true
	}
	f.seq++
	res := chat.RekeyResult{Epoch: uint64(f.seq)}
	for _, id := range f.members[channel] {
		name := displayNick(f.nicks[id], id)
		if ex[strings.ToLower(f.nicks[id])] {
			res.Removed = append(res.Removed, name)
		} else {
			res.Sent = append(res.Sent, name)
		}
	}
	return res, nil
}
