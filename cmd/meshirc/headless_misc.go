package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/thegriglat/meshirc/internal/chat"
	"github.com/thegriglat/meshirc/internal/tui"
)

// format renders an event line; EvAway needs the client for the text.
func (h *headless) format(ev chat.Event) string {
	if ev.Type == chat.EvAway {
		if text, ok := h.c.PeerAway(ev.Text); ok {
			return fmt.Sprintf("AWAY %s %s", ev.Text, escape(text))
		}
		return "BACK " + ev.Text
	}
	return formatEvent(ev)
}

// execMisc runs /away, /ping, /retry and /set.
func (h *headless) execMisc(ctx context.Context, cmd tui.Command) error {
	c := h.c
	switch cmd.Kind {
	case tui.CmdAway:
		return c.SetAway(ctx, cmd.Text)
	case tui.CmdPing:
		target := cmd.Target
		if target == "" {
			if !strings.HasPrefix(h.cur, "@") {
				return fmt.Errorf("usage: /ping nick")
			}
			target = h.cur
		}
		res, err := c.Ping(ctx, target, false)
		if errors.Is(err, chat.ErrNotConnected) {
			h.printf("NOTICE * connecting to %s", res.Peer)
			res, err = c.Ping(ctx, target, true)
		}
		if errors.Is(err, chat.ErrNotConnected) {
			return fmt.Errorf("no connection to %s (offline?)", res.Peer)
		}
		if err != nil {
			return err
		}
		how := "direct"
		if res.Relayed {
			how = "relayed"
		}
		h.printf("PONG %s %d %s", res.Peer, res.RTT.Milliseconds(), how)
	case tui.CmdRetry:
		n, err := c.Retry(ctx, cmd.Channel)
		if err != nil {
			return err
		}
		h.printf("FOUND %s %d", bufName(cmd.Channel), n)
	case tui.CmdSet:
		keys := chat.SettingKeys()
		if cmd.Target != "" {
			keys = []string{cmd.Target}
		}
		if cmd.N == 1 {
			if _, err := c.SetSetting(cmd.Target, cmd.Text); err != nil {
				return err
			}
		}
		for _, k := range keys {
			v, err := c.Setting(k)
			if err != nil {
				return err
			}
			h.printf("SET %s %s", k, escape(v))
		}
	}
	return nil
}
