package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/thegriglat/meshirc/internal/chat"
	"github.com/thegriglat/meshirc/internal/model"
)

// SetTopic implements chat.Backend: stores a topic message, makes it the
// topic and emits EvMessage and EvTopic.
func (f *FakeBackend) SetTopic(ctx context.Context, channel, text string) error {
	text = strings.TrimSpace(text)
	f.mu.Lock()
	f.record("SetTopic %s %s", channel, text)
	if _, ok := f.channels[channel]; !ok {
		f.mu.Unlock()
		return fmt.Errorf("not in %s", channel)
	}
	m := f.setTopicLocked(model.Message{Buffer: channel, Author: FakeSelfID, Nick: f.nick, Text: text, Mine: true})
	f.mu.Unlock()
	mm, tm := m, m
	f.emit(chat.Event{Type: chat.EvMessage, Buffer: channel, Msg: &mm})
	f.emit(chat.Event{Type: chat.EvTopic, Buffer: channel, Msg: &tm})
	return nil
}

// setTopicLocked stores m as a topic message and makes it current.
func (f *FakeBackend) setTopicLocked(m model.Message) model.Message {
	m.Kind = model.KindTopic
	m = f.store(m)
	if f.topics == nil {
		f.topics = map[string]model.Message{}
	}
	f.topics[m.Buffer] = m
	return m
}

// Topic implements chat.Backend.
func (f *FakeBackend) Topic(channel string) (model.Message, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.topics[channel]
	return t, ok
}

// Query implements chat.Backend.
func (f *FakeBackend) Query(target string) (string, error) {
	f.mu.Lock()
	id, err := f.resolve(stripShort(target))
	if err == nil && id == FakeSelfID {
		err = errors.New("that is you")
	}
	if err != nil {
		f.mu.Unlock()
		return "", err
	}
	f.record("Query %s", id)
	nick := f.nicks[id]
	f.mu.Unlock()
	buf := model.DMBuffer(id)
	f.emit(chat.Event{Type: chat.EvDMOpened, Buffer: buf, Text: nick})
	return buf, nil
}

// demoTopic gives #demo a topic set by alice before its history. Only the
// topic: the line that set it is older than the history kept, so tests
// counting the demo history are not affected.
func (f *FakeBackend) demoTopic(at time.Time) {
	if f.topics == nil {
		f.topics = map[string]model.Message{}
	}
	f.topics["#demo"] = model.Message{ID: "fake-demo-topic", Buffer: "#demo", Author: FakeAliceID, Nick: "alice",
		Kind: model.KindTopic, TS: at.Add(-time.Minute),
		Text: "demo channel: alice and bob chat here; try /topic, /query bob, /help"}
}
