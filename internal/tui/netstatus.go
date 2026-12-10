package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/thegriglat/meshirc/internal/chat"
	"github.com/thegriglat/meshirc/internal/model"
)

// Network and delivery status: the header says whether a channel is still
// searching for peers or how many are online, whether a DM peer is online,
// and the network state in the status buffer; own channel messages sent
// while nobody was there are marked until a peer shows up.

// pendingNote marks an own channel message sent while the channel had no
// peers: it is in the log and goes out with the next heads sync.
const pendingNote = " (no peers yet, will sync)"

// colOnline marks peers that are connected right now.
var colOnline = ac{Light: "28", Dark: "114"}

// netState is what the backend reported about the network.
type netState struct {
	status chat.NetStatus
	known  bool            // status was reported at least once
	online map[string]bool // peer ID -> connected (EvPresence / PeerOnline)
}

// applyPeers handles EvPeers: counts, the network state, clearing pending
// marks once a channel has peers, refreshing the member list.
func (m *Model) applyPeers(ev chat.Event) tea.Cmd {
	if ev.Buffer == "" {
		m.peers[""] = ev.Count
		if ev.Net != nil {
			m.net.status, m.net.known = *ev.Net, true
		}
		return nil
	}
	old, had := m.peers[ev.Buffer]
	m.peers[ev.Buffer] = ev.Count
	_, b := m.find(ev.Buffer)
	if b == nil {
		return nil
	}
	if ev.Count > 0 {
		for _, it := range b.items {
			if it.pending {
				it.pending, it.cache = false, nil
			}
		}
	}
	if b.isChannel() && (!had || old != ev.Count) {
		return m.membersCmd(b.name)
	}
	return nil
}

// applyPresence handles EvPresence.
func (m *Model) applyPresence(ev chat.Event) {
	id, ok := strings.CutPrefix(ev.Buffer, "@")
	if !ok || id == "" {
		return
	}
	if m.net.online == nil {
		m.net.online = map[string]bool{}
	}
	m.net.online[id] = ev.Count > 0
}

// peerOnline reports a DM peer's presence: from events, else asked once.
func (m *Model) peerOnline(id string) bool {
	if on, ok := m.net.online[id]; ok {
		return on
	}
	on := m.b.PeerOnline(id)
	if m.net.online == nil {
		m.net.online = map[string]bool{}
	}
	m.net.online[id] = on
	return on
}

// afterMessage runs after a live EvMessage was added: marks an own message
// sent into an empty channel and refreshes the member list when the author
// is new to it.
func (m *Model) afterMessage(msg model.Message) tea.Cmd {
	_, b := m.find(msg.Buffer)
	if b == nil || !b.isChannel() {
		return nil
	}
	if msg.Mine && m.peers[b.name] == 0 && msg.ID != "" {
		for i := len(b.items) - 1; i >= 0; i-- {
			if it := b.items[i]; it.kind == itemMsg && it.msg.ID == msg.ID {
				it.pending, it.cache = true, nil
				break
			}
		}
	}
	if msg.Author != "" && !m.mem.has(b.name, msg.Author) {
		return m.membersCmd(b.name)
	}
	return nil
}

// pendingMark appends the pending note to the rendered lines of it (on the
// last line if it fits, else on a line of its own, right-aligned).
func pendingMark(it *item, lines []string, w int) []string {
	if !it.pending || len(lines) == 0 {
		return lines
	}
	st := styleDim.Italic(true)
	last := lines[len(lines)-1]
	if lipgloss.Width(last)+len(pendingNote) <= w {
		out := append([]string(nil), lines...)
		out[len(out)-1] = last + st.Render(pendingNote)
		return out
	}
	note := truncate(strings.TrimSpace(pendingNote), w)
	return append(append([]string(nil), lines...), strings.Repeat(" ", max(w-lipgloss.Width(note), 0))+st.Render(note))
}

// headerInfo is the description after the buffer title in the header.
func (m *Model) headerInfo(b *buffer) []seg {
	sep := seg{" · ", styleDim}
	switch {
	case b.isChannel():
		n := m.peers[b.name]
		var out []seg
		if n == 0 {
			out = append(out, seg{"searching for peers…", styleHighlight})
		} else {
			out = append(out, seg{fmt.Sprintf("%d online", n), lipgloss.NewStyle().Foreground(colOnline)})
		}
		if k := len(m.mem.lists[b.name]); k > 0 {
			out = append(out, sep, seg{fmt.Sprintf("%d known", k), styleDim})
		}
		return out
	case b.isDM():
		if m.peerOnline(strings.TrimPrefix(b.name, "@")) {
			return []seg{{"online", lipgloss.NewStyle().Foreground(colOnline)}, sep,
				{"messages go through only while both are online", styleDim}}
		}
		return []seg{{"offline", styleErr}, sep,
			{"messages go through only while both are online", styleDim}}
	}
	return m.netInfo()
}

// netInfo describes the network for the status buffer header.
func (m *Model) netInfo() []seg {
	if !m.net.known {
		return []seg{{"server messages and notices", styleDim}}
	}
	s := m.net.status
	sep := seg{" · ", styleDim}
	out := []seg{{fmt.Sprintf("%d meshirc %s", s.Peers, plural(s.Peers, "peer", "peers")), styleText}}
	if s.Limited > 0 {
		out = append(out, sep, seg{fmt.Sprintf("%d only via relay (limited, no chat)", s.Limited), styleHighlight})
	}
	switch {
	case !s.DHT:
		out = append(out, sep, seg{"dht off", styleDim})
	case s.DHTReady:
		out = append(out, sep, seg{fmt.Sprintf("dht connected (%d connections)", s.Conns), styleDim})
	default:
		out = append(out, sep, seg{"dht: connecting to bootstrap peers…", styleHighlight})
	}
	return out
}

// netSegs is the network part of the status bar: meshirc peers, relayed
// ones, and the DHT state dimmed ("dht 108" = connections).
func (m *Model) netSegs() []seg {
	n := m.peers[""]
	if !m.net.known {
		return []seg{{fmt.Sprintf("  %d %s", n, plural(n, "peer", "peers")), lipgloss.NewStyle()}}
	}
	s := m.net.status
	out := []seg{{fmt.Sprintf("  %d %s", s.Peers, plural(s.Peers, "peer", "peers")), lipgloss.NewStyle()}}
	if s.Limited > 0 {
		out = append(out, seg{fmt.Sprintf(" (%d relayed)", s.Limited), lipgloss.NewStyle().Foreground(colHighlight)})
	}
	switch {
	case !s.DHT:
	case s.DHTReady:
		out = append(out, seg{fmt.Sprintf("  dht %d", s.Conns), lipgloss.NewStyle().Foreground(colDim)})
	default:
		out = append(out, seg{"  dht connecting", lipgloss.NewStyle().Foreground(colDim)})
	}
	return out
}

// peersText is the /peers line.
func (m *Model) peersText(cur *buffer) string {
	s := m.net.status
	if !m.net.known {
		s.Peers = m.peers[""]
	}
	text := fmt.Sprintf("meshirc peers: %d", s.Peers)
	if s.Limited > 0 {
		text += fmt.Sprintf(" (%d only via relay)", s.Limited)
	}
	if m.net.known {
		switch {
		case !s.DHT:
			text += ", dht off"
		case s.DHTReady:
			text += fmt.Sprintf(", dht connected (%d connections)", s.Conns)
		default:
			text += ", dht connecting"
		}
	}
	if cur.isChannel() {
		text += fmt.Sprintf("; in %s: %d online", cur.name, m.peers[cur.name])
	}
	return text
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
