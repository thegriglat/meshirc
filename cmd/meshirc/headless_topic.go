package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/thegriglat/meshirc/internal/model"
	"github.com/thegriglat/meshirc/internal/tui"
)

// topicCmd runs /topic, /query and /close in headless mode.
func (h *headless) topicCmd(ctx context.Context, cmd tui.Command) error {
	switch cmd.Kind {
	case tui.CmdTopic:
		if !strings.HasPrefix(h.cur, "#") {
			return errors.New("/topic works in a channel buffer")
		}
		if cmd.Text == "" && !cmd.Clear {
			t, ok := h.c.Topic(h.cur)
			if !ok {
				h.printf("NOTOPIC %s", h.cur)
				return nil
			}
			h.printf("%s", topicLine(h.cur, &t))
			return nil
		}
		return h.c.SetTopic(ctx, h.cur, cmd.Text)
	case tui.CmdQuery:
		buf, err := h.c.Query(cmd.Target)
		if err != nil {
			return err
		}
		h.setBuffer(buf)
	case tui.CmdClose:
		// headless has no buffer list: closing only leaves the buffer
		if cmd.Target != "" && cmd.Target != h.cur {
			return fmt.Errorf("/close in headless mode closes only the current buffer")
		}
		if strings.HasPrefix(h.cur, "#") {
			return fmt.Errorf("use /leave %s to leave the channel", h.cur)
		}
		h.setBuffer("")
	}
	return nil
}

// topicLine is "TOPIC <buffer> <nick·abcd> <rfc3339 ts> <text>".
func topicLine(buf string, t *model.Message) string {
	return fmt.Sprintf("TOPIC %s %s %s %s", bufName(buf), who(t), t.TS.UTC().Format(time.RFC3339), escape(t.Text))
}
