package tui

import (
	"sort"
	"time"

	"github.com/thegriglat/meshirc/internal/chat"
)

// Network status of FakeBackend: known peers are online unless SetOnline
// took them offline; SimulateDiscovery plays the "searching for peers"
// phase of a real start.

// onlineIn counts the online members of channel (besides self). f.mu held.
func (f *FakeBackend) onlineIn(channel string) int {
	n := 0
	for _, id := range f.members[channel] {
		if !f.offline[id] {
			n++
		}
	}
	return n
}

func (f *FakeBackend) netLocked() chat.NetStatus {
	n := 0
	for id := range f.nicks {
		if !f.offline[id] {
			n++
		}
	}
	s := chat.NetStatus{Peers: n, DHT: true, DHTReady: !f.dhtWait}
	if s.DHTReady {
		s.Conns = 40 + n
	}
	return s
}

// ChannelStatus implements chat.Backend.
func (f *FakeBackend) ChannelStatus(channel string) (int, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.channels[channel]; !ok {
		return 0, false
	}
	n := f.onlineIn(channel)
	return n, n == 0
}

// PeerOnline implements chat.Backend.
func (f *FakeBackend) PeerOnline(peerID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if peerID == FakeSelfID {
		return true
	}
	_, known := f.nicks[peerID]
	return known && !f.offline[peerID]
}

// NetStatus implements chat.Backend.
func (f *FakeBackend) NetStatus() chat.NetStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.netLocked()
}

// Members implements chat.Backend: self, the channel's peers and the
// authors of its messages.
func (f *FakeBackend) Members(channel string) []chat.Member {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.channels[channel]; !ok {
		return nil
	}
	in := map[string]bool{}
	for _, id := range f.members[channel] {
		in[id] = true
	}
	byID := map[string]chat.Member{FakeSelfID: {ID: FakeSelfID, Nick: f.nick, Online: true, Self: true}}
	add := func(id, nick string) {
		if _, ok := byID[id]; ok || id == "" {
			return
		}
		if n, ok := f.nicks[id]; ok {
			nick = n
		}
		byID[id] = chat.Member{ID: id, Nick: nick, Online: in[id] && !f.offline[id]}
	}
	for _, id := range f.members[channel] {
		add(id, "")
	}
	for _, m := range f.msgs[channel] {
		add(m.Author, m.Nick)
	}
	out := make([]chat.Member, 0, len(byID))
	for _, m := range byID {
		out = append(out, m)
	}
	chat.SortMembers(out)
	return out
}

// AddMember makes peer id (with nick) a member of channel, online.
func (f *FakeBackend) AddMember(channel, id, nick string) {
	f.mu.Lock()
	f.nicks[id] = nick
	f.members[channel] = append(f.members[channel], id)
	n := f.onlineIn(channel)
	f.mu.Unlock()
	f.emit(chat.Event{Type: chat.EvPeers, Buffer: channel, Count: n})
	f.emitNet()
}

// SetOnline connects or disconnects a fake peer and emits what a real
// backend would: EvPresence, EvPeers of its channels and of the network,
// and "nick·abcd joined" / "left" notices in its channels.
func (f *FakeBackend) SetOnline(id string, on bool) { f.setOnline(id, on, true) }

func (f *FakeBackend) setOnline(id string, on, announce bool) {
	f.mu.Lock()
	verb := " left"
	if on {
		verb = " joined"
	}
	who := displayNick(f.nicks[id], id)
	announce = announce && f.offline[id] == on // the state changes
	if on {
		delete(f.offline, id)
	} else {
		f.offline[id] = true
	}
	var evs []chat.Event
	chans := make([]string, 0, len(f.channels))
	for c := range f.channels {
		chans = append(chans, c)
	}
	sort.Strings(chans)
	for _, c := range chans {
		for _, mid := range f.members[c] {
			if mid == id {
				evs = append(evs, chat.Event{Type: chat.EvPeers, Buffer: c, Count: f.onlineIn(c)})
				if announce {
					evs = append(evs, chat.Event{Type: chat.EvNotice, Buffer: c, Text: who + verb})
				}
				break
			}
		}
	}
	f.mu.Unlock()
	f.emit(chat.Event{Type: chat.EvPresence, Buffer: "@" + id, Count: boolInt(on)})
	for _, ev := range evs {
		f.emit(ev)
	}
	f.emitNet()
}

// SetDHTReady sets whether the fake DHT has bootstrapped.
func (f *FakeBackend) SetDHTReady(ready bool) {
	f.mu.Lock()
	f.dhtWait = !ready
	f.mu.Unlock()
	f.emitNet()
}

func (f *FakeBackend) emitNet() {
	f.mu.Lock()
	s := f.netLocked()
	f.mu.Unlock()
	f.emit(chat.Event{Type: chat.EvPeers, Count: s.Peers, Net: &s})
}

// SimulateDiscovery plays a start-up: everyone offline and the DHT
// bootstrapping, then after step the DHT is ready, after 2*step alice is
// found, after 3*step bob.
func (f *FakeBackend) SimulateDiscovery(step time.Duration) {
	f.SetDHTReady(false)
	f.setOnline(FakeAliceID, false, false)
	f.setOnline(FakeBobID, false, false)
	go func() {
		for _, do := range []func(){
			func() { f.SetDHTReady(true) },
			func() { f.SetOnline(FakeAliceID, true) },
			func() { f.SetOnline(FakeBobID, true) },
		} {
			select {
			case <-time.After(step):
			case <-f.closed:
				return
			}
			do()
		}
	}()
}
