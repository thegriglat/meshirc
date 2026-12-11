package tui

// /away, /ping, /retry and /set.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/thegriglat/meshirc/internal/chat"
)

// Command kinds of this file, numbered apart from the main list.
const (
	CmdAway  CmdKind = 100 + iota // Text: away message ("" = back)
	CmdPing                       // Target: nick or peer ID ("" = the peer of the DM buffer)
	CmdRetry                      // Channel ("" = every channel)
	// CmdSet: Target = key ("" = list all); N = 1 when a value is given,
	// then Text = the value ("" = reset to the default).
	CmdSet
)

// resetValue given to /set resets a setting to its default.
const resetValue = "-"

// parseMisc parses the commands of this file; ok is false for other names.
func parseMisc(name, rest string, args []string) (c Command, ok bool, err error) {
	switch name {
	case "away":
		return Command{Kind: CmdAway, Text: strings.TrimSpace(rest)}, true, nil
	case "back":
		if len(args) != 0 {
			return Command{}, true, usage("/back")
		}
		return Command{Kind: CmdAway}, true, nil
	case "ping":
		if len(args) > 1 {
			return Command{}, true, usage("/ping [nick]")
		}
		c := Command{Kind: CmdPing}
		if len(args) == 1 {
			c.Target = args[0]
		}
		return c, true, nil
	case "retry":
		c, err := optChannel(CmdRetry, args, "/retry [#chan]")
		return c, true, err
	case "set":
		key, val := nextToken(rest)
		c := Command{Kind: CmdSet, Target: strings.ToLower(key)}
		if val = strings.TrimSpace(val); val != "" {
			c.N = 1
			if val != resetValue {
				c.Text = val
			}
		}
		return c, true, nil
	}
	return Command{}, false, nil
}

// miscState is the Model state of this file and settings.go.
type miscState struct {
	away      string   // own away message, "" = not away
	highlight []string // /set highlight words
	bell      bool     // /set bell
	blurred   bool     // the terminal window lost focus (focus reporting)
}

// Messages of this file.
type (
	// awayMsg: /away done; text is the own away message now.
	awayMsg struct {
		buffer, text string
	}
	// pingConnectMsg: the peer is not connected; say so and connect.
	pingConnectMsg struct {
		buffer string
		res    chat.PingResult
	}
	// settingMsg: /set key value done.
	settingMsg struct {
		buffer, key, value, effective string
	}
)

// updateMisc handles the messages of this file; ok is false for others.
func (m *Model) updateMisc(msg tea.Msg) (tea.Cmd, bool) {
	switch msg := msg.(type) {
	case tea.FocusMsg:
		m.misc.blurred = false
	case tea.BlurMsg:
		m.misc.blurred = true
	case awayMsg:
		m.misc.away = msg.text
		if msg.text == "" {
			m.addLine(msg.buffer, itemNotice, "you are no longer marked as away")
		} else {
			m.addLine(msg.buffer, itemNotice, "you are marked as away: "+msg.text)
		}
	case pingConnectMsg:
		m.addLine(msg.buffer, itemNotice, "no connection to "+m.peerName(msg.res.Peer)+", connecting…")
		return m.pingCmd(msg.buffer, msg.res.Peer, true), true
	case settingMsg:
		m.applySetting(msg.key, msg.effective)
		text := msg.key + " = " + showValue(msg.value)
		if msg.effective != msg.value {
			text += " (saved; " + showValue(msg.effective) + " is in effect, from the command line)"
		}
		m.addLine(msg.buffer, itemNotice, text)
	default:
		return nil, false
	}
	return nil, true
}

// applyAway follows EvAway: the own state goes to the status bar (the
// /away reply prints its line), a peer's change is a line in the buffer it
// was learned in. In a DM only "back" is printed: going away is already
// announced there by the automatic reply.
func (m *Model) applyAway(ev chat.Event) {
	if ev.Text == m.selfID {
		m.misc.away = m.b.Away()
		return
	}
	if ev.Buffer == "" {
		return
	}
	who := m.peerName(ev.Text)
	text, away := m.b.PeerAway(ev.Text)
	switch {
	case away && strings.HasPrefix(ev.Buffer, "@"):
	case away:
		m.addLine(ev.Buffer, itemNotice, who+" is away: "+text)
	default:
		m.addLine(ev.Buffer, itemNotice, who+" is back")
	}
}

// peerName is "nick·abcd" of a peer ID.
func (m *Model) peerName(id string) string { return peerDisplay(m.b, id) }

// peerDisplay is "nick·abcd" of a peer ID ("?·abcd" if the nick is
// unknown). Safe outside Update: NickOf never blocks.
func peerDisplay(b chat.Backend, id string) string {
	nick := stripShort(b.NickOf(id))
	if nick == shortID(id) {
		nick = ""
	}
	return displayNick(nick, id)
}

func (m *Model) executeMisc(c Command) tea.Cmd {
	b := m.b
	cur := m.current()
	here := cur.name
	fail := func(err error) tea.Cmd {
		m.addLine(here, itemError, err.Error())
		return nil
	}
	switch c.Kind {
	case CmdAway:
		text := c.Text
		return m.do(here, func(ctx context.Context) (tea.Msg, error) {
			if err := b.SetAway(ctx, text); err != nil {
				return nil, err
			}
			return awayMsg{buffer: here, text: b.Away()}, nil
		})

	case CmdPing:
		target := c.Target
		if target == "" {
			if !cur.isDM() {
				return fail(usage("/ping nick (or /ping in a DM buffer)"))
			}
			target = cur.name[1:]
		}
		return m.pingCmd(here, target, false)

	case CmdRetry:
		ch := c.Channel
		where := "all channels"
		if ch != "" {
			where = ch
		}
		m.addLine(here, itemNotice, "searching for peers in "+where+"…")
		return m.do(here, func(ctx context.Context) (tea.Msg, error) {
			ctx, cancel := context.WithTimeout(ctx, time.Minute)
			defer cancel()
			n, err := b.Retry(ctx, ch)
			if errors.Is(err, chat.ErrNoDHT) {
				return nil, errors.New("peer search needs the DHT (started with --no-dht)")
			}
			if err != nil {
				return nil, err
			}
			prefix := ""
			if ch != "" {
				prefix = ch + ": "
			}
			switch n {
			case 0:
				return lineMsg{buffer: here, text: prefix + "no peers found yet"}, nil
			case 1:
				return lineMsg{buffer: here, text: prefix + "found 1 peer"}, nil
			}
			return lineMsg{buffer: here, text: fmt.Sprintf("%sfound %d peers", prefix, n)}, nil
		})

	case CmdSet:
		return m.setCmd(here, c)
	}
	return nil
}

// pingCmd pings target; without a connection it comes back as
// pingConnectMsg (connect == false) or reports the peer offline.
func (m *Model) pingCmd(buffer, target string, connect bool) tea.Cmd {
	b := m.b
	return m.do(buffer, func(ctx context.Context) (tea.Msg, error) {
		res, err := b.Ping(ctx, target, connect)
		name := peerDisplay(b, res.Peer)
		switch {
		case errors.Is(err, chat.ErrNotConnected) && !connect:
			return pingConnectMsg{buffer: buffer, res: res}, nil
		case errors.Is(err, chat.ErrNotConnected):
			return lineMsg{buffer: buffer, text: "no connection to " + name + " (offline?)"}, nil
		case err != nil:
			return nil, err
		}
		how := "direct"
		if res.Relayed {
			how = "relayed"
		}
		return lineMsg{buffer: buffer, text: fmt.Sprintf("pong from %s: %s (%s)", name, fmtRTT(res.RTT), how)}, nil
	})
}

// fmtRTT renders a round trip time in milliseconds.
func fmtRTT(d time.Duration) string {
	ms := float64(d) / float64(time.Millisecond)
	if ms < 10 {
		return fmt.Sprintf("%.1f ms", ms)
	}
	return fmt.Sprintf("%.0f ms", ms)
}
