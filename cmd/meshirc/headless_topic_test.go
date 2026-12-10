package main

import (
	"testing"
	"time"

	"github.com/thegriglat/meshirc/internal/chat"
	"github.com/thegriglat/meshirc/internal/model"
)

func TestFormatTopic(t *testing.T) {
	tm := &model.Message{Buffer: "#c", Author: pid, Nick: "bob", Kind: model.KindTopic, Text: "new\ttopic",
		TS: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)}
	cases := []struct {
		ev   chat.Event
		want string
	}{
		{chat.Event{Type: chat.EvMessage, Buffer: "#c", Msg: tm}, `SETTOPIC #c bob·ioc4 new\ttopic`},
		{chat.Event{Type: chat.EvTopic, Buffer: "#c", Msg: tm}, `TOPIC #c bob·ioc4 2026-12-10T12:00:00Z new\ttopic`},
	}
	for _, c := range cases {
		if got := formatEvent(c.ev); got != c.want {
			t.Errorf("formatEvent = %q, want %q", got, c.want)
		}
	}
}
