package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/thegriglat/meshirc/internal/chat"
	"github.com/thegriglat/meshirc/internal/tui"
)

// execPeers runs /whois, /ignore, /unignore and /notify. ok is false for
// other commands. Output lines:
//
//	WHOIS <peerID> nick=<nick> fp=<xxxx-xxxx-xxxx-xxxx-xxxx> age=<age1…|-> conn=<direct|relay|limited|none|self>
//	      last=<rfc3339|-> channels=<#a,#b|-> was=<nick,nick|-> ignored=<yes|no>
//	IGNORED <peerID> <nick·abcd>        /ignore without argument, then OK <n> ignored
//	NOTIFY <buffer> <all|mentions|none>  /notify
//
// An ambiguous nick is an ERROR listing the candidates.
func (h *headless) execPeers(cmd tui.Command) (ok bool, err error) {
	c := h.c
	switch cmd.Kind {
	case tui.CmdWhois:
		w, err := c.Whois(cmd.Target)
		if err != nil {
			return true, err
		}
		h.printf("%s", whoisLine(w))
	case tui.CmdIgnore:
		if cmd.Target == "" {
			ids := c.Ignored()
			for _, id := range ids {
				h.printf("IGNORED %s %s", id, escape(nickOf(c, id)))
			}
			h.printf("OK %d ignored", len(ids))
			return true, nil
		}
		id, err := c.Ignore(cmd.Target)
		if err != nil {
			return true, err
		}
		h.printf("OK ignoring %s %s", id, escape(nickOf(c, id)))
	case tui.CmdUnignore:
		id, err := c.Unignore(cmd.Target)
		if err != nil {
			return true, err
		}
		h.printf("OK unignored %s %s", id, escape(nickOf(c, id)))
	case tui.CmdNotify:
		buf := cmd.Target
		if buf == "" {
			buf = h.cur
		}
		if buf == "" {
			return true, errors.New("no current buffer (use /buffer or name one)")
		}
		if cmd.Text != "" {
			canon, err := c.SetNotifyLevel(buf, chat.NotifyLevel(cmd.Text))
			if err != nil {
				return true, err
			}
			buf = canon
		}
		h.printf("NOTIFY %s %s", buf, c.NotifyLevel(buf))
	default:
		return false, nil
	}
	return true, nil
}

func nickOf(c *chat.Client, id string) string {
	n := c.NickOf(id)
	if n == "" {
		n = "?"
	}
	return n + "·" + shortID(id)
}

func whoisLine(w chat.WhoisInfo) string {
	or := func(s string) string {
		if s == "" {
			return "-"
		}
		return escape(s)
	}
	conn := map[string]string{"direct": "direct", "relay": "relay", "relay (limited)": "limited"}[w.Conn]
	switch {
	case w.Self:
		conn = "self"
	case conn == "":
		conn = "none"
	}
	last := "-"
	if !w.LastSeen.IsZero() {
		last = w.LastSeen.UTC().Format(time.RFC3339)
	}
	ign := "no"
	if w.Ignored {
		ign = "yes"
	}
	return fmt.Sprintf("WHOIS %s nick=%s fp=%s age=%s conn=%s last=%s channels=%s was=%s ignored=%s",
		w.PeerID, or(w.Nick), or(strings.ReplaceAll(w.Fingerprint, " ", "-")), or(w.Age), conn, last,
		or(strings.Join(w.Channels, ",")), or(strings.Join(w.PastNicks, ",")), ign)
}
