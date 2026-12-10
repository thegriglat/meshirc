package chat

import (
	"sort"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

// NetStatus is the network state shown by the UI (EvPeers with Buffer "").
type NetStatus struct {
	// Peers: connected meshirc peers (they speak our protocols), whatever
	// channel they are in.
	Peers int
	// Limited: meshirc peers reachable only over a limited (relayed)
	// connection; the chat does not flow over those.
	Limited int
	// Conns: all libp2p connections, mostly DHT / IPFS nodes.
	Conns int
	// DHT: the DHT runs at all (off in --no-dht / tests).
	DHT bool
	// DHTReady: the DHT has peers (bootstrap worked), so channel
	// discovery can succeed.
	DHTReady bool
}

// Member is someone known in a channel.
type Member struct {
	ID     string
	Nick   string // bare nick, "" if unknown
	Online bool   // in the channel's topic right now (self always)
	Self   bool
}

const (
	// peersDebounce coalesces bursts of connection events into one check.
	peersDebounce = 300 * time.Millisecond
	// connsEvery: changes of NetStatus.Conns alone (DHT churn) are reported
	// at most this often.
	connsEvery = 10 * time.Second
	// DefaultPresenceGrace: a peer missing from a channel's topic for less
	// than this is not reported as having left.
	DefaultPresenceGrace = 30 * time.Second
)

// ChannelStatus implements Backend.
func (c *Client) ChannelStatus(channel string) (online int, searching bool) {
	ch := c.channel(channel)
	if ch == nil {
		return 0, false
	}
	n := len(ch.topic.Peers())
	return n, n == 0
}

// PeerOnline implements Backend.
func (c *Client) PeerOnline(peerID string) bool {
	p, err := peer.Decode(peerID)
	if err != nil || p == c.self {
		return err == nil
	}
	return c.n.Online(p)
}

// NetStatus implements Backend.
func (c *Client) NetStatus() NetStatus {
	s := c.n.Status()
	return NetStatus{Peers: s.Peers, Limited: s.Limited, Conns: s.Conns, DHT: s.DHT, DHTReady: s.DHTReady}
}

// Members implements Backend: online members first, then by nick.
func (c *Client) Members(channel string) []Member {
	ch := c.channel(channel)
	if ch == nil {
		return nil
	}
	byID := map[string]*Member{c.selfStr: {ID: c.selfStr, Online: true, Self: true}}
	for _, p := range ch.topic.Peers() {
		byID[p.String()] = &Member{ID: p.String(), Online: true}
	}
	authors, err := c.st.ChannelAuthors(ch.name)
	if err != nil {
		c.logf("chat: %s: members: %v", ch.name, err)
	}
	for _, a := range authors {
		if a != "" && byID[a] == nil {
			byID[a] = &Member{ID: a}
		}
	}
	out := make([]Member, 0, len(byID))
	for id, m := range byID {
		m.Nick = c.NickOf(id)
		out = append(out, *m)
	}
	SortMembers(out)
	return out
}

// SortMembers orders members online first, then by nick (case-insensitive),
// then by ID.
func SortMembers(ms []Member) {
	sort.Slice(ms, func(i, j int) bool {
		a, b := ms[i], ms[j]
		if a.Online != b.Online {
			return a.Online
		}
		if x, y := strings.ToLower(a.Nick), strings.ToLower(b.Nick); x != y {
			return x < y
		}
		return a.ID < b.ID
	})
}

// --- change detection ---

func (c *Client) kickPeers() {
	select {
	case c.peersKick <- struct{}{}:
	default:
	}
}

// peersState is what peersLoop last reported.
type peersState struct {
	net    NetStatus
	netAt  time.Time // when net was last emitted (zero: never)
	chans  map[string]int
	online map[string]bool // peer ID → reported online (absent = offline)
	// topic presence per channel, for "joined" / "left" notices
	present map[string]map[string]bool      // channel → peer ID → announced as joined
	gone    map[string]map[string]time.Time // channel → peer ID → missing since
	first   map[string]map[string]time.Time // channel → peer ID → seen since, not announced yet
}

// peersLoop reports changes of the network state, channel peer counts and
// peer presence. It is driven by node change events (connect, disconnect,
// identify, topic join/leave), debounced; the PeersInterval ticker is only
// a safety net.
func (c *Client) peersLoop() {
	stop := c.n.OnChange(c.kickPeers)
	defer stop()
	t := time.NewTicker(c.opts.PeersInterval)
	defer t.Stop()
	st := &peersState{chans: map[string]int{}, online: map[string]bool{},
		present: map[string]map[string]bool{}, gone: map[string]map[string]time.Time{},
		first: map[string]map[string]time.Time{}}
	for {
		c.emitPeers(st, time.Now())
		select {
		case <-c.ctx.Done():
			return
		case <-t.C:
		case <-c.peersKick:
			select {
			case <-c.ctx.Done():
				return
			case <-time.After(peersDebounce):
			}
		}
	}
}

// emitPeers emits EvPeers / EvPresence for everything that changed since st.
func (c *Client) emitPeers(st *peersState, now time.Time) {
	net := c.NetStatus()
	if netChanged(st.net, net, st.netAt, now) {
		st.net, st.netAt = net, now
		n := net
		c.emit(Event{Type: EvPeers, Count: n.Peers, Net: &n})
	}

	cur := map[string]int{}
	for _, ch := range c.sortedChannels() {
		peers := ch.topic.Peers()
		cur[ch.name] = len(peers)
		c.notePresence(st, ch.name, peers, now)
	}
	for name := range st.chans {
		if _, ok := cur[name]; !ok {
			delete(st.chans, name)
			delete(st.present, name)
			delete(st.gone, name)
			delete(st.first, name)
		}
	}
	names := make([]string, 0, len(cur))
	for name := range cur {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		n := cur[name]
		if old, ok := st.chans[name]; ok && old == n {
			continue
		}
		st.chans[name] = n
		c.emit(Event{Type: EvPeers, Buffer: name, Count: n})
	}

	// Presence of everyone we might talk to: known nicks and DM buffers.
	c.mu.Lock()
	ids := make([]string, 0, len(c.nicks)+len(c.dmOpened))
	for id := range c.nicks {
		ids = append(ids, id)
	}
	for buf := range c.dmOpened {
		ids = append(ids, strings.TrimPrefix(buf, "@"))
	}
	c.mu.Unlock()
	sort.Strings(ids)
	for i, id := range ids {
		if i > 0 && ids[i-1] == id {
			continue
		}
		p, err := peer.Decode(id)
		if err != nil || p == c.self {
			continue
		}
		on := c.n.Online(p)
		if on == st.online[id] {
			continue
		}
		if on {
			st.online[id] = true
		} else {
			delete(st.online, id)
		}
		c.emit(Event{Type: EvPresence, Buffer: "@" + id, Count: boolCount(on)})
	}
}

// notePresence emits "<nick·abcd> joined" when a peer appears in a
// channel's topic and "<nick·abcd> left" once it has been gone for the
// presence grace period: a short reconnect produces neither. A peer whose
// nick is not known yet is announced once it is (its messages usually
// arrive with the first heads sync), or after the grace period anyway.
func (c *Client) notePresence(st *peersState, channel string, peers []peer.ID, now time.Time) {
	present, gone, first := st.present[channel], st.gone[channel], st.first[channel]
	if present == nil {
		present, gone, first = map[string]bool{}, map[string]time.Time{}, map[string]time.Time{}
		st.present[channel], st.gone[channel], st.first[channel] = present, gone, first
	}
	grace := c.opts.presenceGrace
	if grace <= 0 {
		grace = DefaultPresenceGrace
	}
	here := make(map[string]bool, len(peers))
	for _, p := range peers {
		id := p.String()
		here[id] = true
		delete(gone, id)
		if present[id] {
			continue
		}
		since, waiting := first[id]
		if !waiting {
			since = now
			first[id] = now
		}
		if c.NickOf(id) != "" || now.Sub(since) >= grace {
			delete(first, id)
			present[id] = true
			c.notice(channel, "%s joined", c.displayNick(id))
		}
	}
	for id := range first {
		if !here[id] {
			delete(first, id)
		}
	}
	ids := make([]string, 0, len(present))
	for id := range present {
		if !here[id] {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		since, ok := gone[id]
		if !ok {
			gone[id] = now
			continue
		}
		if now.Sub(since) >= grace {
			delete(gone, id)
			delete(present, id)
			c.notice(channel, "%s left", c.displayNick(id))
		}
	}
}

// netChanged: anything but Conns changed, or Conns changed and the last
// report is older than connsEvery (or there was none).
func netChanged(old, cur NetStatus, at, now time.Time) bool {
	if at.IsZero() {
		return true
	}
	oc, cc := old, cur
	oc.Conns, cc.Conns = 0, 0
	if oc != cc {
		return true
	}
	return old.Conns != cur.Conns && now.Sub(at) >= connsEvery
}

func boolCount(b bool) int {
	if b {
		return 1
	}
	return 0
}
