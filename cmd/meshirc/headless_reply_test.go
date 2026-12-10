package main

import (
	"testing"

	"github.com/thegriglat/meshirc/internal/chat"
	"github.com/thegriglat/meshirc/internal/model"
)

func TestFormatReply(t *testing.T) {
	m := &model.Message{Buffer: "#c", Author: "12D3KooWbob0", Nick: "bob", Kind: model.KindText, Text: "ok",
		Reply: "bafyx", Quote: &model.Quote{Author: "12D3KooWa11c", Nick: "alice", Kind: model.KindText, Text: "friday?"}}
	got := formatEvent(chat.Event{Type: chat.EvMessage, Buffer: "#c", Msg: m})
	if want := "QUOTE #c alice·a11c: friday?\nMSG #c bob·bob0: ok"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	m.Quote = nil
	if got := formatEvent(chat.Event{Type: chat.EvMessage, Buffer: "#c", Msg: m}); got != "QUOTE #c ?: \nMSG #c bob·bob0: ok" {
		t.Fatalf("got %q", got)
	}
	// plain messages are unchanged
	m.Reply = ""
	if got := formatEvent(chat.Event{Type: chat.EvMessage, Buffer: "#c", Msg: m}); got != "MSG #c bob·bob0: ok" {
		t.Fatalf("got %q", got)
	}
}
