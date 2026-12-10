package tui

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/thegriglat/meshirc/internal/chat"
	"github.com/thegriglat/meshirc/internal/model"
)

// FakeAlice2ID is a second "alice" with a different key: SpoofAlice makes
// her appear (the demo shows the nick warning with her).
const FakeAlice2ID = "12D3KooWFakeAlice2xxxxxxxxxxxxxxxxxxxxxxxxxxxxx9f2c"

// fakePeers is the /whois, /ignore and /notify state of FakeBackend.
type fakePeers struct {
	init    bool
	ignored []string
	notify  map[string]chat.NotifyLevel
	past    map[string][]string // peer → earlier nicks, newest first
	age     map[string]string
	conn    map[string]string
}

// peerState returns the state, filled with demo data on first use. f.mu
// must be held.
func (f *FakeBackend) peerState() *fakePeers {
	p := &f.peers
	if !p.init {
		p.init = true
		p.notify = map[string]chat.NotifyLevel{}
		p.past = map[string][]string{FakeBobID: {"bobby"}}
		p.age = map[string]string{FakeAliceID: "age1fakealicefakealicefakealicefakealicefakealicefakeal1ce"}
		p.conn = map[string]string{FakeAliceID: "direct", FakeBobID: "relay (limited)"}
	}
	return p
}

func (f *FakeBackend) ignoredLocked(id string) bool {
	return slices.Contains(f.peerState().ignored, id)
}

// visibleLocked drops messages of ignored peers. f.mu must be held.
func (f *FakeBackend) visibleLocked(msgs []model.Message) []model.Message {
	out := msgs[:0]
	for _, m := range msgs {
		if !f.ignoredLocked(m.Author) {
			out = append(out, m)
		}
	}
	return out
}

// injectFiltered reports whether Inject must not show m: the message of an
// ignored peer (kept if it is a channel message, dropped if a DM).
func (f *FakeBackend) injectFiltered(m model.Message) bool {
	f.mu.Lock()
	ign := f.ignoredLocked(m.Author)
	f.mu.Unlock()
	if ign && strings.HasPrefix(m.Buffer, "#") {
		f.AddMessage(m)
	}
	return ign
}

// resolveLocked finds a peer by nick, nick·abcd or ID (self excluded).
func (f *FakeBackend) resolveLocked(target string) (string, error) {
	if strings.HasPrefix(target, "12D3KooW") {
		return target, nil
	}
	nick, suffix, _ := strings.Cut(target, "·")
	var ids []string
	for id, n := range f.nicks {
		if strings.EqualFold(n, nick) && strings.HasSuffix(id, suffix) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	switch len(ids) {
	case 0:
		return "", fmt.Errorf("unknown peer %q", target)
	case 1:
		return ids[0], nil
	}
	e := &chat.AmbiguousError{Nick: nick, IDs: ids}
	for _, id := range ids {
		e.Candidates = append(e.Candidates, displayNick(f.nicks[id], id))
	}
	return "", e
}

// Whois implements chat.Backend.
func (f *FakeBackend) Whois(target string) (chat.WhoisInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("Whois %s", target)
	var id string
	if strings.EqualFold(target, f.nick) || target == FakeSelfID {
		id = FakeSelfID
	} else {
		var err error
		if id, err = f.resolveLocked(target); err != nil {
			return chat.WhoisInfo{}, err
		}
	}
	p := f.peerState()
	h := sha256.Sum256([]byte(id))
	w := chat.WhoisInfo{PeerID: id, Nick: f.nicks[id], Self: id == FakeSelfID,
		Fingerprint: chat.FingerprintOf(h[:]), Age: p.age[id], Conn: p.conn[id],
		PastNicks: p.past[id], Ignored: slices.Contains(p.ignored, id)}
	if w.Self {
		w.Nick, w.Age = f.nick, "age1fakefakefake"
	} else if w.Conn == "" {
		w.Conn = "not connected"
	}
	for _, ms := range f.msgs {
		for _, m := range ms {
			if m.Author == id && m.TS.After(w.LastSeen) {
				w.LastSeen = m.TS
			}
		}
	}
	for name := range f.channels {
		in := w.Self || slices.Contains(f.members[name], id) ||
			slices.ContainsFunc(f.msgs[name], func(m model.Message) bool { return m.Author == id })
		if in {
			w.Channels = append(w.Channels, name)
		}
	}
	slices.Sort(w.Channels)
	return w, nil
}

// Ignore implements chat.Backend.
func (f *FakeBackend) Ignore(target string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("Ignore %s", target)
	id, err := f.resolveLocked(target)
	if err != nil {
		return "", err
	}
	p := f.peerState()
	if slices.Contains(p.ignored, id) {
		return id, fmt.Errorf("%s is already ignored", displayNick(f.nicks[id], id))
	}
	p.ignored = append(p.ignored, id)
	return id, nil
}

// Unignore implements chat.Backend.
func (f *FakeBackend) Unignore(target string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("Unignore %s", target)
	id, err := f.resolveLocked(target)
	if err != nil {
		return "", err
	}
	p := f.peerState()
	i := slices.Index(p.ignored, id)
	if i < 0 {
		return id, fmt.Errorf("%s is not ignored", displayNick(f.nicks[id], id))
	}
	p.ignored = slices.Delete(p.ignored, i, i+1)
	return id, nil
}

// Ignored implements chat.Backend.
func (f *FakeBackend) Ignored() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.peerState().ignored)
}

// NotifyLevel implements chat.Backend.
func (f *FakeBackend) NotifyLevel(buffer string) chat.NotifyLevel {
	f.mu.Lock()
	defer f.mu.Unlock()
	if l, ok := f.peerState().notify[strings.ToLower(buffer)]; ok {
		return l
	}
	return chat.NotifyAll
}

// SetNotifyLevel implements chat.Backend.
func (f *FakeBackend) SetNotifyLevel(buffer string, level chat.NotifyLevel) (string, error) {
	if _, ok := chat.ParseNotifyLevel(string(level)); !ok {
		return "", fmt.Errorf("unknown notify level %q", level)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("SetNotifyLevel %s %s", buffer, level)
	if !strings.HasPrefix(buffer, "#") {
		id, err := f.resolveLocked(strings.TrimPrefix(buffer, "@"))
		if err != nil {
			return "", err
		}
		buffer = model.DMBuffer(id)
	}
	f.peerState().notify[strings.ToLower(buffer)] = level
	return buffer, nil
}

// SpoofAlice makes a second alice (FakeAlice2ID) write to buffer, with the
// warning the real backend gives for a nick taken by another key.
func (f *FakeBackend) SpoofAlice(buffer string) {
	f.mu.Lock()
	f.nicks[FakeAlice2ID] = "alice"
	f.mu.Unlock()
	f.emit(chat.Event{Type: chat.EvWarning, Buffer: buffer, Text: fmt.Sprintf(
		"warning: nick alice is now used by a different key (alice·%s, before: alice·%s) — /whois to check",
		shortID(FakeAlice2ID), shortID(FakeAliceID))})
	f.Inject(model.Message{Buffer: buffer, Author: FakeAlice2ID, Nick: "alice", Kind: model.KindText,
		TS: time.Now(), Text: "hi, it's alice from my new laptop - send me the invite link again?"})
}
