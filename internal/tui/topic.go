package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/thegriglat/meshirc/internal/chat"
	"github.com/thegriglat/meshirc/internal/model"
)

// topicClearArg is the /topic argument that removes the topic.
const topicClearArg = "-"

// parseTopicCmds parses /topic, /close and /query.
func parseTopicCmds(name, rest string) (Command, error) {
	rest = strings.TrimSpace(rest)
	switch name {
	case "topic":
		if rest == topicClearArg {
			return Command{Kind: CmdTopic, Clear: true}, nil
		}
		return Command{Kind: CmdTopic, Text: rest}, nil
	case "close":
		if len(strings.Fields(rest)) > 1 {
			return Command{}, usage("/close [buffer]")
		}
		return Command{Kind: CmdClose, Target: rest}, nil
	}
	// query: with a text it is /msg (as in IRC clients)
	target, text := nextToken(rest)
	if target == "" {
		return Command{}, usage("/query nick")
	}
	if text = strings.TrimSpace(text); text != "" {
		return Command{Kind: CmdMsg, Target: target, Text: text}, nil
	}
	return Command{Kind: CmdQuery, Target: target}, nil
}

// executeTopic runs /topic, /close and /query.
func (m *Model) executeTopic(c Command) tea.Cmd {
	b := m.b
	cur := m.current()
	here := cur.name
	fail := func(err error) tea.Cmd {
		m.addLine(here, itemError, err.Error())
		return nil
	}
	switch c.Kind {
	case CmdTopic:
		if !cur.isChannel() {
			return fail(errors.New("/topic works in a channel buffer"))
		}
		if c.Text == "" && !c.Clear {
			m.addLine(here, itemNotice, topicInfo(here, cur.topic))
			return nil
		}
		text := c.Text
		return m.do(here, func(ctx context.Context) (tea.Msg, error) {
			return nil, b.SetTopic(ctx, here, text)
		})

	case CmdClose:
		i, err := m.closeTarget(c.Target)
		if err != nil {
			return fail(err)
		}
		m.closeBuffer(m.buffers[i].name)
		return nil

	case CmdQuery:
		target := c.Target
		return m.do(here, func(context.Context) (tea.Msg, error) {
			buf, err := b.Query(target)
			if err != nil {
				return nil, err
			}
			return openMsg{buffer: buf, focus: true}, nil
		})
	}
	return nil
}

// closeTarget finds the buffer /close means: the current one, or one named
// by its name ("@peerID", "#chan"), title ("@nick·abcd") or nick.
func (m *Model) closeTarget(arg string) (int, error) {
	i := m.cur
	if arg != "" {
		i = -1
		key := strings.ToLower(strings.TrimPrefix(arg, "@"))
		var hits []int
		for j, b := range m.buffers {
			title := strings.ToLower(strings.TrimPrefix(b.title, "@"))
			switch {
			case b.isStatus() && key == "status",
				strings.EqualFold(b.name, arg),
				b.isDM() && strings.EqualFold(b.name[1:], key),
				title == key,
				b.isDM() && strings.ToLower(stripShort(title)) == key:
				hits = append(hits, j)
			}
		}
		switch len(hits) {
		case 0:
			return -1, fmt.Errorf("no buffer %s", arg)
		case 1:
			i = hits[0]
		default:
			var names []string
			for _, j := range hits {
				names = append(names, m.buffers[j].title)
			}
			return -1, fmt.Errorf("%s is ambiguous: %s", arg, strings.Join(names, ", "))
		}
	}
	b := m.buffers[i]
	switch {
	case b.isStatus():
		return -1, errors.New("the status buffer cannot be closed")
	case b.isChannel():
		return -1, fmt.Errorf("use /leave %s to leave the channel", b.name)
	}
	return i, nil
}

// topicInfo is what /topic without text prints.
func topicInfo(ch string, t *model.Message) string {
	if t == nil {
		return "no topic in " + ch
	}
	when := t.TS.Local().Format("2006-01-02 15:04")
	who := displayNick(t.Nick, t.Author)
	if t.Text == "" {
		return fmt.Sprintf("no topic in %s (removed by %s, %s)", ch, who, when)
	}
	return fmt.Sprintf("topic of %s: %s (set by %s, %s)", ch, sanitize(t.Text), who, when)
}

// loadTopic fills a new channel buffer's topic from the backend.
func (m *Model) loadTopic(b *buffer) {
	if !b.isChannel() {
		return
	}
	if t, ok := m.b.Topic(b.name); ok {
		b.topic = &t
	}
}

// applyTopic handles chat.EvTopic.
func (m *Model) applyTopic(ev chat.Event) {
	if ev.Msg == nil {
		return
	}
	if _, b := m.find(ev.Buffer); b != nil {
		t := *ev.Msg
		b.topic = &t
	}
}

// topicSeg is the header part after a channel name: its topic, dimmed and
// cut to room cells (nothing when there is no topic or no room).
func topicSeg(b *buffer, room int) []seg {
	if !b.isChannel() || b.topic == nil || b.topic.Text == "" {
		return nil
	}
	const pad = "  "
	room -= len(pad)
	if room < 4 {
		return nil
	}
	return []seg{{pad + truncate(sanitize(b.topic.Text), room), styleDim}}
}

// topicLine renders a topic message in the timeline: one dimmed line
// "alice·abcd set the topic: …" with the notice marker.
func topicLine(m *model.Message) (col string, colW int, body string, st lipgloss.Style) {
	body = displayNick(m.Nick, m.Author) + " set the topic: " + sanitize(m.Text)
	if m.Text == "" {
		body = displayNick(m.Nick, m.Author) + " removed the topic"
	}
	return styleDim.Render(markNotice), len(markNotice), body, styleDim
}
