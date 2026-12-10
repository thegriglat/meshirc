package chat

import (
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/thegriglat/meshirc/internal/model"
)

func TestChannelStatusAndPresence(t *testing.T) {
	a := newTC(t, "alice", "")
	b := newTC(t, "bob", "")
	for _, x := range []*tc{a, b} {
		if err := x.Join(ctx(t), "#st", sec("st")); err != nil {
			t.Fatal(err)
		}
	}
	if on, searching := a.ChannelStatus("#st"); on != 0 || !searching {
		t.Fatalf("alone: online %d searching %v", on, searching)
	}
	if on, searching := a.ChannelStatus("#nope"); on != 0 || searching {
		t.Fatalf("not joined: %d %v", on, searching)
	}
	if a.PeerOnline(b.SelfID()) || !a.PeerOnline(a.SelfID()) || a.PeerOnline("garbage") {
		t.Fatal("PeerOnline before connect")
	}
	ns := a.NetStatus()
	if ns.Peers != 0 || ns.DHT {
		t.Fatalf("net before connect: %+v", ns)
	}

	connect(t, b, a)
	a.waitPeers("#st", 1)
	b.waitPeers("#st", 1)
	if on, searching := a.ChannelStatus("#st"); on != 1 || searching {
		t.Fatalf("connected: online %d searching %v", on, searching)
	}
	if !a.PeerOnline(b.SelfID()) || !b.PeerOnline(a.SelfID()) {
		t.Fatal("PeerOnline after connect")
	}
	a.waitFor("net status with a meshirc peer", func(ev Event) bool {
		return ev.Type == EvPeers && ev.Buffer == "" && ev.Net != nil && ev.Net.Peers == 1 && ev.Count == 1
	})

	send(t, b, "#st", "hi from bob")
	a.waitMsg("#st", "hi from bob")
	// bob's nick is known now: his presence is reported
	a.waitFor("bob online", func(ev Event) bool {
		return ev.Type == EvPresence && ev.Buffer == "@"+b.SelfID() && ev.Count == 1
	})
	ms := a.Members("#st")
	if len(ms) != 2 || !ms[0].Online || !ms[1].Online {
		t.Fatalf("members: %+v", ms)
	}
	for _, m := range ms {
		if m.ID == b.SelfID() && m.Nick != "bob" || m.ID == a.SelfID() && (!m.Self || m.Nick != "alice") {
			t.Fatalf("member %+v", m)
		}
	}

	bobJoined := func(ev Event) bool {
		return ev.Type == EvNotice && ev.Buffer == "#st" && strings.HasSuffix(ev.Text, "·"+shortID(b.SelfID())+" joined")
	}
	a.waitFor("bob joined notice", bobJoined)

	b.close()
	a.waitFor("bob left notice", func(ev Event) bool {
		return ev.Type == EvNotice && ev.Buffer == "#st" && ev.Text == "bob·"+shortID(b.SelfID())+" left"
	})
	a.waitFor("#st empty again", func(ev Event) bool {
		return ev.Type == EvPeers && ev.Buffer == "#st" && ev.Count == 0
	})
	a.waitFor("bob offline", func(ev Event) bool {
		return ev.Type == EvPresence && ev.Buffer == "@"+b.SelfID() && ev.Count == 0
	})
	if on, searching := a.ChannelStatus("#st"); on != 0 || !searching {
		t.Fatalf("after bob left: %d %v", on, searching)
	}
	ms = a.Members("#st")
	if len(ms) != 2 || !ms[0].Self || ms[1].ID != b.SelfID() || ms[1].Online {
		t.Fatalf("members after bob left: %+v", ms)
	}
	deadline := time.Now().Add(10 * time.Second)
	for a.PeerOnline(b.SelfID()) && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	err := a.Send(ctx(t), model.DMBuffer(b.SelfID()), model.KindText, "you there?")
	if err == nil || !strings.Contains(err.Error(), "offline") {
		t.Fatalf("DM to an offline peer: %v", err)
	}
}

func TestSortMembers(t *testing.T) {
	ms := []Member{{ID: "4", Nick: "zed"}, {ID: "3", Nick: "Bob", Online: true}, {ID: "2", Nick: "amy"}, {ID: "1", Nick: "carl", Online: true}}
	SortMembers(ms)
	var got []string
	for _, m := range ms {
		got = append(got, m.ID)
	}
	if strings.Join(got, "") != "3124" {
		t.Fatal(got)
	}
}

// TestPresenceNotices drives notePresence with synthetic times: joined at
// once for a known nick, a short absence is silent, a long one is "left",
// an unknown nick is announced after the grace period.
func TestPresenceNotices(t *testing.T) {
	a := newTC(t, "alice", "")
	b := newTC(t, "bob", "")
	e := newTC(t, "eve", "")
	a.mu.Lock()
	a.evs = nil
	a.mu.Unlock()
	a.Client.mu.Lock()
	a.nicks[b.SelfID()] = "bob"
	a.Client.mu.Unlock()
	pb, pe := b.n.ID(), e.n.ID()
	st := &peersState{present: map[string]map[string]bool{}, gone: map[string]map[string]time.Time{},
		first: map[string]map[string]time.Time{}}
	t0 := time.Now()
	at := func(s float64) time.Time { return t0.Add(time.Duration(s * float64(time.Second))) }
	notices := func() []string {
		time.Sleep(50 * time.Millisecond)
		a.mu.Lock()
		defer a.mu.Unlock()
		var out []string
		for _, ev := range a.evs {
			if ev.Type == EvNotice && ev.Buffer == "#p" {
				out = append(out, ev.Text)
			}
		}
		a.evs = nil
		return out
	}
	bob, eve := "bob·"+shortID(pb.String()), "?·"+shortID(pe.String())
	expect := func(step string, want ...string) {
		t.Helper()
		got := notices()
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Fatalf("%s: got %q, want %q", step, got, want)
		}
	}
	a.notePresence(st, "#p", []peer.ID{pb, pe}, at(0))
	expect("appear", bob+" joined")
	a.notePresence(st, "#p", []peer.ID{pb}, at(1)) // short reconnect of bob below
	a.notePresence(st, "#p", nil, at(1.5))
	a.notePresence(st, "#p", []peer.ID{pb}, at(2))
	expect("short absence")
	a.notePresence(st, "#p", []peer.ID{pb, pe}, at(2.5))
	a.notePresence(st, "#p", []peer.ID{pb, pe}, at(4.6))
	expect("unknown nick after grace", eve+" joined")
	a.notePresence(st, "#p", []peer.ID{pe}, at(5))
	a.notePresence(st, "#p", []peer.ID{pe}, at(6))
	expect("gone shorter than grace")
	a.notePresence(st, "#p", []peer.ID{pe}, at(7.1))
	expect("gone longer than grace", bob+" left")
}
