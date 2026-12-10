package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/thegriglat/meshirc/internal/chat"
	"github.com/thegriglat/meshirc/internal/model"
	"github.com/thegriglat/meshirc/internal/tui"
)

func TestFormatBlock(t *testing.T) {
	m := &model.Message{Buffer: "#art", Author: "12D3KooWxxxxb0b0", Nick: "bob", Kind: model.KindBlock,
		Text: " /\\_/\\\n( o.o\x1b)\n > ^ <"}
	got := formatEvent(chat.Event{Type: chat.EvMessage, Buffer: "#art", Msg: m})
	want := "BLOCK #art bob·b0b0 3\n|  /\\\\_/\\\\\n| ( o.o)\n|  > ^ <"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestHeadlessArtList(t *testing.T) {
	var out bytes.Buffer
	h := &headless{out: &out, artDir: t.TempDir()}
	if err := h.artCmd(context.Background(), tui.Command{Kind: tui.CmdArt}); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); !strings.Contains(s, "ART slap builtin\n") || !strings.Contains(s, "OK ") {
		t.Fatal(s)
	}
	out.Reset()
	if err := h.artCmd(context.Background(), tui.Command{Kind: tui.CmdArt, Text: "--init"}); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	_ = h.artCmd(context.Background(), tui.Command{Kind: tui.CmdArt})
	if !strings.Contains(out.String(), "ART slap override ") {
		t.Fatal(out.String())
	}
	if err := h.artCmd(context.Background(), tui.Command{Kind: tui.CmdArt, Text: "slap bob"}); err == nil {
		t.Fatal("sent without a buffer")
	}
}
