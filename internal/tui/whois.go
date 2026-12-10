package tui

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/thegriglat/meshirc/internal/chat"
	"github.com/thegriglat/meshirc/internal/model"
)

// Commands of whois.go (numbered apart from the iota list in commands.go
// so that additions there never collide).
const (
	CmdWhois    CmdKind = 200 + iota // Target
	CmdIgnore                        // Target ("" = list the ignored peers)
	CmdUnignore                      // Target
	CmdNotify                        // Target: buffer ("" = current); Text: level ("" = show it)
)

const notifyUsage = "/notify [#chan|@nick|N] [all|mentions|none]"

// parsePeerCommand parses /whois, /ignore, /unignore and /notify.
func parsePeerCommand(name string, args []string) (Command, error) {
	switch name {
	case "whois", "wi":
		if len(args) != 1 {
			return Command{}, usage("/whois nick|nick·abcd|peerID")
		}
		return Command{Kind: CmdWhois, Target: args[0]}, nil
	case "ignore":
		if len(args) > 1 {
			return Command{}, usage("/ignore [nick|peerID]")
		}
		c := Command{Kind: CmdIgnore}
		if len(args) == 1 {
			c.Target = args[0]
		}
		return c, nil
	case "unignore":
		if len(args) != 1 {
			return Command{}, usage("/unignore nick|peerID")
		}
		return Command{Kind: CmdUnignore, Target: args[0]}, nil
	case "notify":
		c := Command{Kind: CmdNotify}
		switch len(args) {
		case 0:
		case 1:
			if l, ok := chat.ParseNotifyLevel(args[0]); ok {
				c.Text = string(l)
			} else {
				c.Target = args[0]
			}
		case 2:
			l, ok := chat.ParseNotifyLevel(args[1])
			if !ok {
				return Command{}, usage(notifyUsage)
			}
			c.Target, c.Text = args[0], string(l)
		default:
			return Command{}, usage(notifyUsage)
		}
		return c, nil
	}
	return Command{}, fmt.Errorf("unknown command /%s", name)
}

// applyMsg is a result that changes the model itself (run in Update).
type applyMsg func(*Model) tea.Cmd

// executePeers runs /whois, /ignore, /unignore and /notify.
func (m *Model) executePeers(c Command) tea.Cmd {
	b := m.b
	here := m.current().name
	switch c.Kind {
	case CmdWhois:
		return m.do(here, func(context.Context) (tea.Msg, error) {
			w, err := b.Whois(c.Target)
			if err != nil {
				return nil, err
			}
			return applyMsg(func(m *Model) tea.Cmd {
				for _, r := range whoisLines(w, time.Now()) {
					m.addLineLink(here, itemNotice, r.text, r.link)
				}
				return nil
			}), nil
		})

	case CmdIgnore:
		if c.Target == "" {
			return m.do(here, func(context.Context) (tea.Msg, error) {
				ids := b.Ignored()
				if len(ids) == 0 {
					return lineMsg{buffer: here, text: "nobody is ignored"}, nil
				}
				names := make([]string, len(ids))
				for i, id := range ids {
					names[i] = peerName(b, id)
				}
				return lineMsg{buffer: here, text: "ignored: " + strings.Join(names, ", ")}, nil
			})
		}
		return m.do(here, func(context.Context) (tea.Msg, error) {
			id, err := b.Ignore(c.Target)
			if err != nil {
				return nil, err
			}
			return applyMsg(func(m *Model) tea.Cmd {
				m.hideAuthor(id)
				m.addLine(here, itemNotice, "ignoring "+peerName(b, id)+
					": messages hidden, DMs and invites dropped (/unignore to undo)")
				return nil
			}), nil
		})

	case CmdUnignore:
		return m.do(here, func(context.Context) (tea.Msg, error) {
			id, err := b.Unignore(c.Target)
			if err != nil {
				return nil, err
			}
			return applyMsg(func(m *Model) tea.Cmd {
				m.addLine(here, itemNotice, "no longer ignoring "+peerName(b, id))
				// bring back what was hidden: their messages were stored
				var cmds []tea.Cmd
				for _, buf := range m.buffers {
					if buf.isChannel() {
						cmds = append(cmds, m.historyCmd(buf.name, model.Cursor{}))
					}
				}
				return tea.Batch(cmds...)
			}), nil
		})

	case CmdNotify:
		return m.notifyCmd(here, c.Target, chat.NotifyLevel(c.Text))
	}
	return nil
}

// hideAuthor removes the shown messages of an ignored peer from every
// buffer; they stay stored, so /unignore brings them back through History.
func (m *Model) hideAuthor(id string) {
	for _, b := range m.buffers {
		kept := b.items[:0]
		for _, it := range b.items {
			if it.kind == itemMsg && it.msg.Author == id {
				delete(b.ids, it.msg.ID)
				continue
			}
			kept = append(kept, it)
		}
		clear(b.items[len(kept):])
		b.items = kept
		m.clampScroll(b)
	}
}

// peerName is "nick·abcd" of a peer ID (or the bare short ID).
func peerName(b chat.Backend, id string) string {
	n := b.NickOf(id)
	if strings.Contains(n, "·") {
		return n
	}
	if n == "" {
		return shortID(id)
	}
	return displayNick(n, id)
}

// whoisRow is one /whois line; link, if set, is a long value (peer ID,
// age key) shown on its own unindented line so it can be copied whole.
type whoisRow struct{ text, link string }

func (r whoisRow) String() string {
	if r.link == "" {
		return r.text
	}
	return r.text + " " + r.link
}

// whoisLines renders a WhoisInfo as a few dim lines.
func whoisLines(w chat.WhoisInfo, now time.Time) []whoisRow {
	name := displayNick(w.Nick, w.PeerID)
	if w.Self {
		name += " (you)"
	}
	row := func(k, v string) whoisRow { return whoisRow{text: fmt.Sprintf("  %-12s %s", k, v)} }
	long := func(k, v string) whoisRow { return whoisRow{text: "  " + k + ":", link: v} }
	lines := []whoisRow{{text: name}, long("peer id", w.PeerID)}
	if w.Fingerprint != "" {
		lines = append(lines, row("fingerprint", w.Fingerprint+"  (check it in person)"))
	}
	if w.Age != "" {
		lines = append(lines, long("age key", w.Age))
	}
	if !w.Self {
		lines = append(lines, row("connection", w.Conn))
		seen := "never"
		if !w.LastSeen.IsZero() {
			seen = w.LastSeen.Local().Format("2006-01-02 15:04") + " (" + ago(now.Sub(w.LastSeen)) + ")"
		}
		lines = append(lines, row("last seen", seen))
	}
	chans := "none"
	if len(w.Channels) > 0 {
		chans = strings.Join(w.Channels, " ")
	}
	lines = append(lines, row("channels", chans))
	if len(w.PastNicks) > 0 {
		lines = append(lines, row("was", strings.Join(w.PastNicks, ", ")))
	}
	if w.Ignored {
		lines = append(lines, row("ignored", "yes (/unignore to see them again)"))
	}
	return lines
}

// ago renders a duration as "just now", "5m ago", "3h ago", "2d ago".
func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d/time.Hour))
	}
	return fmt.Sprintf("%dd ago", int(d/(24*time.Hour)))
}

// addWarning adds a line that stands out (chat.EvWarning) to buffer.
func (m *Model) addWarning(name, text string) {
	b := m.lineTarget(name)
	if b == nil {
		b = m.status()
		if name != "" {
			text = "[" + name + "] " + text
		}
	}
	m.appendItem(b, &item{kind: itemNotice, ts: time.Now(), text: sanitize(text), highlight: true})
	if b != m.current() && b.notifyLevel() != chat.NotifyNone {
		b.activity = true
	}
}

// notifyTarget resolves the buffer argument of /notify: "" = current, a
// sidebar number, "#chan", "@nick" or "nick" of an open DM buffer. Other
// names are passed to the backend as they are.
func (m *Model) notifyTarget(arg string) (string, error) {
	if arg == "" {
		if b := m.current(); !b.isStatus() {
			return b.name, nil
		}
		return "", errors.New("/notify works for channels and DMs: name one")
	}
	if n, err := strconv.Atoi(arg); err == nil {
		if n < 1 || n > len(m.buffers) {
			return "", fmt.Errorf("no buffer %d", n)
		}
		if b := m.buffers[n-1]; !b.isStatus() {
			return b.name, nil
		}
		return "", errors.New("/notify works for channels and DMs")
	}
	if strings.HasPrefix(arg, "#") {
		for _, b := range m.buffers {
			if strings.EqualFold(b.name, arg) {
				return b.name, nil
			}
		}
		return arg, nil
	}
	want := strings.ToLower(strings.TrimPrefix(arg, "@"))
	for _, b := range m.buffers {
		if !b.isDM() {
			continue
		}
		t := strings.ToLower(strings.TrimPrefix(b.title, "@"))
		if t == want || strings.ToLower(stripShort(t)) == want || strings.ToLower(b.name[1:]) == want {
			return b.name, nil
		}
	}
	return "@" + strings.TrimPrefix(arg, "@"), nil
}

func (m *Model) notifyCmd(here, arg string, level chat.NotifyLevel) tea.Cmd {
	target, err := m.notifyTarget(arg)
	if err != nil {
		m.addLine(here, itemError, err.Error())
		return nil
	}
	if level == "" {
		_, b := m.find(target)
		lv := m.b.NotifyLevel(target)
		if b != nil {
			lv = b.notifyLevel()
		}
		m.addLine(here, itemNotice, fmt.Sprintf("notify %s: %s  (all | mentions | none)", m.bufferLabel(target), lv))
		return nil
	}
	b := m.b
	return m.do(here, func(context.Context) (tea.Msg, error) {
		buf, err := b.SetNotifyLevel(target, level)
		if err != nil {
			return nil, err
		}
		return applyMsg(func(m *Model) tea.Cmd {
			for _, ob := range m.buffers {
				if strings.EqualFold(ob.name, buf) {
					ob.notify = level
					if level == chat.NotifyNone {
						ob.unread, ob.highlight, ob.activity = 0, false, false
					}
				}
			}
			m.addLine(here, itemNotice, fmt.Sprintf("notify %s: %s", m.bufferLabel(buf), level))
			return nil
		}), nil
	})
}

// bufferLabel is how a buffer is named in messages: its sidebar title if
// open.
func (m *Model) bufferLabel(name string) string {
	for _, b := range m.buffers {
		if strings.EqualFold(b.name, name) {
			return b.title
		}
	}
	return name
}
