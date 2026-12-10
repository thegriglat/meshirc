package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/thegriglat/meshirc/internal/chat"
	"github.com/thegriglat/meshirc/internal/invite"
	"github.com/thegriglat/meshirc/internal/model"
	"github.com/thegriglat/meshirc/internal/node"
	"github.com/thegriglat/meshirc/internal/tui"
)

// Headless mode: one command per stdin line (TUI syntax, see tui.ParseCommand,
// plus "/goto #x" (or "/buffer", "/b") to switch the current buffer, "/id" and
// "/history [n]"), one line per event on stdout. Line formats (fields are
// space separated; "*" stands for the status buffer; free text is last and
// has newlines/control characters escaped):
//
//	SELF <peerID>                       at startup
//	ADDR <multiaddr>                    at startup, one per listen address
//	ID <id card>                        at startup and for /id
//	NICK <nick>                         at startup and on change
//	MSG <buffer> <nick·abcd>: <text>
//	BLOCK <buffer> <nick·abcd> <n>      a block, then n lines "| <line>" (headless_art.go)
//	ACTION <buffer> <nick·abcd> <text>
//	QUOTE <buffer> <nick·abcd>: <text>  before the MSG/ACTION/BLOCK of a reply: what it answers ("?: " = not cached)
//	FILE <buffer> <name> <size> <cid> <nick·abcd>   (name quoted if needed)
//	INVITE <buffer> <nick·abcd> <link>
//	NOTICE <buffer> <text>
//	WARNING <buffer> <text>             e.g. a nick now used by a different key
//	ERROR <buffer> <text>               also for failed commands
//	JOINED <buffer> / PARTED <buffer>
//	DM <buffer> <nick>                  a DM buffer was opened
//	PEERS <buffer> <count>              channel: peers online in it; "*": meshirc peers
//	NET <peers> <relayed> dht=<off|connecting|ready> conns=<n>   network state changed
//	PRESENCE <@peerID> <online|offline> a known peer connected or disconnected
//	TRANSFER <buffer> <text>
//	LINK <channel|target> <link>        /create, /link, /invite returning a link
//	OK <text>                           other successful commands
//	WHO <channel> <nick·abcd>...
//	CONNECTED <count> <peerID>...       /peers
//	HIST <buffer> <rfc3339 ts> <nick·abcd>: <text>   /history
//	FILES <buffer> <name> <size> <cid> <nick·abcd> <rfc3339 ts>   /files [all] [text], then OK <n> files
//	BUFFER <buffer>                     current buffer changed
//	SETTOPIC <buffer> <nick·abcd> <text>  a topic line of the channel log ("" = removed)
//	TOPIC <buffer> <nick·abcd> <rfc3339 ts> <text>  current topic changed, and for /topic
//	NOTOPIC <buffer>                    /topic when none was ever set
//	AWAY <peerID> <text> / BACK <peerID>  away state of a peer (or self) changed
//	PONG <peerID> <ms> direct|relayed   /ping; "NOTICE * connecting to …" first if needed
//	FOUND <channel|*> <n>               /retry: distinct peers found
//	SET <key> <value>                   /set (one line per setting without a key)
//	ART <name> builtin|own|override [path]   /art (headless_art.go)
//	WHOIS / IGNORED / NOTIFY            see headless_peers.go
//	DELETED <buffer> <id> <nick·abcd>   a message was retracted by its author (/delete)
//	REKEY <channel> <epoch> sent=<ids> removed=<ids> nokey=<ids>   /rekey (comma-separated lists)
//	EVENT <type> <buffer> <text>        any other event (fallback)
//
// Stdin EOF or /quit shuts down.
func runHeadless(ctx context.Context, c *chat.Client, n *node.Node, artDir string, in io.Reader, out io.Writer) error {
	h := &headless{c: c, n: n, out: out, artDir: artDir}
	h.printf("SELF %s", c.SelfID())
	for _, a := range n.Addrs() {
		h.printf("ADDR %s", a)
	}
	h.printf("ID %s", c.IDCard())
	h.printf("NICK %s", c.Nick())

	evDone := make(chan struct{})
	go func() {
		defer close(evDone)
		for ev := range c.Events() {
			h.printf("%s", h.format(ev))
		}
	}()

	lines := make(chan string)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(in)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			select {
			case lines <- sc.Text():
			case <-ctx.Done():
				return
			}
		}
	}()

loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case line, ok := <-lines:
			if !ok {
				break loop
			}
			if h.handle(ctx, line) == errQuit {
				break loop
			}
		}
	}
	c.Close()
	<-evDone
	return nil
}

type headless struct {
	c      *chat.Client
	n      *node.Node
	cur    string
	artDir string // /art folder ("" = art.DefaultDir())

	mu  sync.Mutex
	out io.Writer
}

func (h *headless) printf(format string, args ...any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	fmt.Fprintf(h.out, format+"\n", args...)
}

func (h *headless) setBuffer(b string) {
	if b != h.cur {
		h.cur = b
		h.printf("BUFFER %s", bufName(b))
	}
}

func (h *headless) handle(ctx context.Context, line string) error {
	err := h.exec(ctx, line)
	if err != nil && err != errQuit {
		h.printf("ERROR * %s", escape(err.Error()))
	}
	return err
}

func (h *headless) exec(ctx context.Context, line string) error {
	cctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	c := h.c

	// Headless-only commands.
	if fields := strings.Fields(line); len(fields) > 0 && strings.HasPrefix(line, "/") {
		switch strings.ToLower(fields[0]) {
		case "/goto", "/buffer", "/b":
			if len(fields) != 2 {
				return fmt.Errorf("usage: /goto #chan|@peerID")
			}
			b := fields[1]
			if !strings.HasPrefix(b, "#") && !strings.HasPrefix(b, "@") {
				b = "#" + b
			}
			h.setBuffer(b)
			return nil
		case "/id":
			h.printf("ID %s", c.IDCard())
			return nil
		case "/history":
			limit := 50
			if len(fields) > 1 {
				v, err := strconv.Atoi(fields[1])
				if err != nil {
					return fmt.Errorf("usage: /history [n]")
				}
				limit = v
			}
			msgs, err := c.History(h.cur, limit, model.Cursor{})
			if err != nil {
				return err
			}
			for _, m := range msgs {
				h.printf("HIST %s %s %s: %s", bufName(m.Buffer), m.TS.UTC().Format(time.RFC3339), who(&m), escape(msgText(&m)))
			}
			return nil
		}
	}

	cmd, err := tui.ParseCommand(line)
	if err != nil {
		return err
	}
	needBuf := func() error {
		if h.cur == "" {
			return fmt.Errorf("no current buffer (use /join or /goto)")
		}
		return nil
	}
	channelOr := func(ch string) (string, error) {
		if ch != "" {
			return ch, nil
		}
		if !strings.HasPrefix(h.cur, "#") {
			return "", fmt.Errorf("not in a channel buffer")
		}
		return h.cur, nil
	}

	switch cmd.Kind {
	case tui.CmdNone, tui.CmdClear:
		return nil
	case tui.CmdText, tui.CmdMe:
		if err := needBuf(); err != nil {
			return err
		}
		kind := model.KindText
		if cmd.Kind == tui.CmdMe {
			kind = model.KindAction
		}
		return c.Send(cctx, h.cur, kind, cmd.Text)
	case tui.CmdJoin:
		if err := c.Join(cctx, cmd.Channel, cmd.Secret); err != nil {
			return err
		}
		h.setBuffer(canonical(c, cmd.Channel))
	case tui.CmdJoinLink:
		if err := c.JoinLink(cctx, cmd.Link); err != nil {
			return err
		}
		if inv, err := invite.Parse(cmd.Link); err == nil {
			h.setBuffer(canonical(c, inv.Channel))
		}
	case tui.CmdCreate:
		link, err := c.Create(cctx, cmd.Channel)
		if err != nil {
			return err
		}
		h.printf("LINK %s %s", cmd.Channel, link)
		h.setBuffer(canonical(c, cmd.Channel))
	case tui.CmdPart:
		ch, err := channelOr(cmd.Channel)
		if err != nil {
			return err
		}
		if err := c.Part(ch); err != nil {
			return err
		}
		if strings.EqualFold(ch, h.cur) {
			h.setBuffer("")
		}
	case tui.CmdNick:
		return c.SetNick(cmd.Nick)
	case tui.CmdMsg:
		buf, err := c.Msg(cctx, cmd.Target, cmd.Text)
		if err != nil {
			return err
		}
		h.setBuffer(buf)
	case tui.CmdInvite:
		ch, err := channelOr(cmd.Channel)
		if err != nil {
			return err
		}
		link, err := c.Invite(cctx, cmd.Target, ch)
		if err != nil {
			return err
		}
		if link != "" {
			h.printf("LINK %s %s", cmd.Target, link)
		} else {
			h.printf("OK invited %s to %s", cmd.Target, ch)
		}
	case tui.CmdLink:
		ch, err := channelOr(cmd.Channel)
		if err != nil {
			return err
		}
		link, err := c.InviteLink(ch)
		if err != nil {
			return err
		}
		h.printf("LINK %s %s", ch, link)
	case tui.CmdShare:
		if err := needBuf(); err != nil {
			return err
		}
		for _, p := range cmd.Paths {
			if err := c.Share(cctx, h.cur, p); err != nil {
				return err
			}
			h.printf("OK sharing %s", escape(p))
		}
	case tui.CmdGet:
		if err := needBuf(); err != nil {
			return err
		}
		if cmd.CID == "" {
			return fmt.Errorf("usage: /get <cid|prefix> [dir] (file numbers are a TUI feature)")
		}
		if err := c.Get(cctx, h.cur, cmd.CID, cmd.Dir); err != nil {
			return err
		}
		h.printf("OK getting %s", cmd.CID)
	case tui.CmdFiles:
		scope := ""
		if !cmd.All {
			if err := needBuf(); err != nil {
				return err
			}
			scope = h.cur
		}
		msgs, err := c.Files(scope)
		if err != nil {
			return err
		}
		n := 0
		for _, m := range msgs {
			if cmd.Text != "" && !strings.Contains(strings.ToLower(m.File.Name), strings.ToLower(cmd.Text)) {
				continue
			}
			n++
			h.printf("FILES %s %s %d %s %s %s", bufName(m.Buffer), quoteIfNeeded(m.File.Name), m.File.Size,
				m.File.CID, who(&m), m.TS.UTC().Format(time.RFC3339))
		}
		h.printf("OK %d files", n)
	case tui.CmdWho:
		ch, err := channelOr(cmd.Channel)
		if err != nil {
			return err
		}
		h.printf("WHO %s %s", ch, strings.Join(c.Who(ch), " "))
	case tui.CmdPeers:
		ps := h.n.ConnectedPeers()
		ids := make([]string, len(ps))
		for i, p := range ps {
			ids[i] = p.String()
		}
		h.printf("CONNECTED %d %s", len(ps), strings.Join(ids, " "))
	case tui.CmdHelp:
		h.printf("OK commands: /join /create /leave /nick /msg /query /close /me /reply /topic /invite /link /share /get /files /delete /rekey /whois /ignore /unignore /notify /away /back /ping /retry /set /art /who /peers /id /goto /history /quit")
	case tui.CmdReply:
		if err := needBuf(); err != nil {
			return err
		}
		return h.replyCmd(cctx, cmd.Target, cmd.Text)
	case tui.CmdDelete:
		if err := needBuf(); err != nil {
			return err
		}
		msgs, err := c.History(h.cur, 500, model.Cursor{})
		if err != nil {
			return err
		}
		n := cmd.N
		for i := len(msgs) - 1; i >= 0; i-- {
			m := msgs[i]
			if !m.Mine || (m.Kind != model.KindText && m.Kind != model.KindAction && m.Kind != model.KindFile && m.Kind != model.KindBlock) {
				continue
			}
			if n--; n == 0 {
				return c.Delete(cctx, h.cur, m.ID)
			}
		}
		return fmt.Errorf("no message of yours to delete here")
	case tui.CmdRekey:
		ch, err := channelOr(cmd.Channel)
		if err != nil {
			return err
		}
		res, err := c.Rekey(cctx, ch, cmd.Nicks)
		if err != nil {
			return err
		}
		h.printf("REKEY %s %d sent=%s removed=%s nokey=%s", ch, res.Epoch,
			strings.Join(res.Sent, ","), strings.Join(res.Removed, ","), strings.Join(res.NoKey, ","))
	case tui.CmdTopic, tui.CmdQuery, tui.CmdClose:
		return h.topicCmd(cctx, cmd)
	case tui.CmdArt:
		return h.artCmd(cctx, cmd)
	case tui.CmdQuit:
		return errQuit
	case tui.CmdAway, tui.CmdPing, tui.CmdRetry, tui.CmdSet:
		return h.execMisc(cctx, cmd)
	default:
		if ok, err := h.execPeers(cmd); ok {
			return err
		}
		return fmt.Errorf("command not supported in headless mode")
	}
	return nil
}

// canonical returns the joined channel's own spelling of name.
func canonical(c *chat.Client, name string) string {
	if !strings.HasPrefix(name, "#") {
		name = "#" + name
	}
	for _, ch := range c.Channels() {
		if strings.EqualFold(ch.Name, name) {
			return ch.Name
		}
	}
	return name
}

func bufName(b string) string {
	if b == "" {
		return "*"
	}
	return b
}

func shortID(id string) string {
	if len(id) <= 4 {
		return id
	}
	return id[len(id)-4:]
}

func who(m *model.Message) string {
	nick := m.Nick
	if nick == "" {
		nick = "?"
	}
	return nick + "·" + shortID(m.Author)
}

func msgText(m *model.Message) string {
	if m.Kind == model.KindFile && m.File != nil {
		return fmt.Sprintf("[file %s %d %s]", m.File.Name, m.File.Size, m.File.CID)
	}
	if m.Kind == model.KindDeleted {
		return "[message deleted]"
	}
	return m.Text
}

// escape makes text single-line: backslash, newlines, tabs and other
// control characters are escaped Go-style.
func escape(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case unicode.IsControl(r):
			fmt.Fprintf(&b, `\x%02x`, r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// quoteIfNeeded quotes s when it contains spaces, quotes or control
// characters (so field splitting stays unambiguous).
func quoteIfNeeded(s string) string {
	if s == "" || strings.IndexFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || r == '"' || r == '\\'
	}) >= 0 {
		return strconv.Quote(s)
	}
	return s
}

// formatEvent renders an event as one stdout line.
func formatEvent(ev chat.Event) string {
	buf := bufName(ev.Buffer)
	switch ev.Type {
	case chat.EvMessage:
		m := ev.Msg
		if m == nil {
			return "MSG " + buf + " ?: "
		}
		if m.Buffer != "" {
			buf = bufName(m.Buffer)
		}
		if m.Reply != "" {
			return quoteLine(buf, m) + "\n" + formatMsg(buf, m)
		}
		return formatMsg(buf, m)
	case chat.EvNotice:
		return fmt.Sprintf("NOTICE %s %s", buf, escape(ev.Text))
	case chat.EvWarning:
		return fmt.Sprintf("WARNING %s %s", buf, escape(ev.Text))
	case chat.EvError:
		return fmt.Sprintf("ERROR %s %s", buf, escape(ev.Text))
	case chat.EvJoined:
		return "JOINED " + buf
	case chat.EvParted:
		return "PARTED " + buf
	case chat.EvDMOpened:
		nick := ev.Text
		if nick == "" {
			nick = "?"
		}
		return fmt.Sprintf("DM %s %s", buf, escape(nick))
	case chat.EvPeers:
		if ev.Net != nil && ev.Buffer == "" {
			n := ev.Net
			dht := "off"
			switch {
			case n.DHTReady:
				dht = "ready"
			case n.DHT:
				dht = "connecting"
			}
			return fmt.Sprintf("PEERS %s %d\nNET %d %d dht=%s conns=%d", buf, ev.Count, n.Peers, n.Limited, dht, n.Conns)
		}
		return fmt.Sprintf("PEERS %s %d", buf, ev.Count)
	case chat.EvPresence:
		state := "offline"
		if ev.Count > 0 {
			state = "online"
		}
		return fmt.Sprintf("PRESENCE %s %s", ev.Buffer, state)
	case chat.EvNick:
		return "NICK " + escape(ev.Text)
	case chat.EvTransfer:
		return fmt.Sprintf("TRANSFER %s %s", buf, escape(ev.Text))
	case chat.EvTopic:
		if ev.Msg != nil {
			return topicLine(buf, ev.Msg)
		}
	case chat.EvDeleted:
		if ev.Msg != nil {
			return fmt.Sprintf("DELETED %s %s %s", buf, ev.Msg.ID, who(ev.Msg))
		}
	}
	return fmt.Sprintf("EVENT %d %s %s", ev.Type, buf, escape(ev.Text))
}

// formatMsg is the line(s) of message m of buffer buf.
func formatMsg(buf string, m *model.Message) string {
	switch m.Kind {
	case model.KindAction:
		return fmt.Sprintf("ACTION %s %s %s", buf, who(m), escape(m.Text))
	case model.KindFile:
		if m.File == nil {
			return fmt.Sprintf("FILE %s ? 0 ? %s", buf, who(m))
		}
		return fmt.Sprintf("FILE %s %s %d %s %s", buf, quoteIfNeeded(m.File.Name), m.File.Size, m.File.CID, who(m))
	case model.KindBlock:
		return formatBlock(buf, m)
	case model.KindInvite:
		return fmt.Sprintf("INVITE %s %s %s", buf, who(m), escape(m.Text))
	case model.KindTopic:
		return fmt.Sprintf("SETTOPIC %s %s %s", buf, who(m), escape(m.Text))
	default:
		return fmt.Sprintf("MSG %s %s: %s", buf, who(m), escape(m.Text))
	}
}
