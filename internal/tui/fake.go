package tui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/thegriglat/meshirc/internal/chat"
	"github.com/thegriglat/meshirc/internal/model"
)

var _ chat.Backend = (*FakeBackend)(nil)

// Fake peer IDs used by FakeBackend.
const (
	FakeSelfID  = "12D3KooWFakeSelfxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx5e1f"
	FakeAliceID = "12D3KooWFakeAlicexxxxxxxxxxxxxxxxxxxxxxxxxxxxxxa11c"
	FakeBobID   = "12D3KooWFakeBobxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxb0b0"
)

// FakeBackend is an in-memory chat.Backend for tests and the demo. Sends are
// echoed back as EvMessage; Simulate starts fake peers chatting in #demo.
type FakeBackend struct {
	mu       sync.Mutex
	events   chan chat.Event
	closed   chan struct{}
	once     sync.Once
	nick     string
	channels map[string]model.Channel
	msgs     map[string][]model.Message
	nicks    map[string]string        // peerID -> nick
	members  map[string][]string      // channel -> peer IDs (besides self)
	offline  map[string]bool          // peer ID -> not connected (fake_status.go)
	dhtWait  bool                     // DHT not bootstrapped yet (fake_status.go)
	topics   map[string]model.Message // channel -> current topic (fake_topic.go)
	seq      int

	// Calls records backend calls ("Join #x", "Send #x text hi", ...).
	Calls []string
	// Closed is set by Close.
	Closed bool

	// DownloadDir is where Get saves files when dir is "" (default: a
	// meshirc-demo directory in the system temp dir). Set before use.
	DownloadDir string
	// XferStep is the delay between fake download progress events
	// (default 150ms). Set before use.
	XferStep time.Duration
	// GetErr, if set, makes downloads fail after the first progress
	// event (as a network failure would). Set before use.
	GetErr error

	xferID uint64
	fmisc  fakeMisc // away, ping, retry, settings (fake_misc.go)

	peers fakePeers // /whois, /ignore, /notify (fake_peers.go)
}

// NewFakeBackend returns a fake with the given own nick. Peers alice and bob
// are known (for /msg, /invite, NickOf).
func NewFakeBackend(nick string) *FakeBackend {
	return &FakeBackend{
		events:   make(chan chat.Event, 1024),
		closed:   make(chan struct{}),
		nick:     nick,
		channels: map[string]model.Channel{},
		msgs:     map[string][]model.Message{},
		nicks:    map[string]string{FakeAliceID: "alice", FakeBobID: "bob"},
		members:  map[string][]string{},
		offline:  map[string]bool{},
	}
}

func (f *FakeBackend) emit(ev chat.Event) {
	select {
	case f.events <- ev:
	case <-f.closed:
	}
}

func (f *FakeBackend) record(format string, args ...any) {
	f.Calls = append(f.Calls, fmt.Sprintf(format, args...))
}

func (f *FakeBackend) nextID() string {
	f.seq++
	return fmt.Sprintf("fake-%06d", f.seq)
}

// AddMessage stores m in the history without emitting an event (assigns an
// ID if empty).
func (f *FakeBackend) AddMessage(m model.Message) model.Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.store(m)
}

func (f *FakeBackend) store(m model.Message) model.Message {
	if m.ID == "" {
		m.ID = f.nextID()
	}
	if m.TS.IsZero() {
		m.TS = time.Now()
	}
	if m.Kind == "" {
		m.Kind = model.KindText
	}
	if m.Clock == 0 && strings.HasPrefix(m.Buffer, "#") {
		// like a log entry: 1 + the highest clock seen in the channel
		for _, o := range f.msgs[m.Buffer] {
			m.Clock = max(m.Clock, o.Clock)
		}
		m.Clock++
	}
	f.msgs[m.Buffer] = append(f.msgs[m.Buffer], m)
	return m
}

// Inject stores m and emits it as EvMessage (as if it came from the network).
func (f *FakeBackend) Inject(m model.Message) model.Message {
	if f.injectFiltered(m) {
		return m // an ignored peer
	}
	m = f.AddMessage(m)
	mm := m
	f.emit(chat.Event{Type: chat.EvMessage, Buffer: m.Buffer, Msg: &mm})
	return m
}

// Events implements chat.Backend.
func (f *FakeBackend) Events() <-chan chat.Event { return f.events }

// Nick implements chat.Backend.
func (f *FakeBackend) Nick() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.nick
}

// SetNick implements chat.Backend.
func (f *FakeBackend) SetNick(nick string) error {
	if strings.TrimSpace(nick) == "" || strings.ContainsAny(nick, " \t") {
		return errors.New("invalid nick")
	}
	f.mu.Lock()
	f.nick = nick
	f.record("SetNick %s", nick)
	f.mu.Unlock()
	f.emit(chat.Event{Type: chat.EvNick, Text: nick})
	return nil
}

// SelfID implements chat.Backend.
func (f *FakeBackend) SelfID() string { return FakeSelfID }

// Join implements chat.Backend.
func (f *FakeBackend) Join(ctx context.Context, channel, secret string) error {
	if !strings.HasPrefix(channel, "#") || len(channel) < 2 {
		return fmt.Errorf("bad channel %q", channel)
	}
	f.mu.Lock()
	f.record("Join %s %s", channel, secret)
	_, already := f.channels[channel]
	if !already {
		f.channels[channel] = model.Channel{Name: channel, Secret: secret, JoinedAt: time.Now()}
		if f.members[channel] == nil {
			f.members[channel] = []string{FakeAliceID}
		}
	}
	n := f.onlineIn(channel)
	f.mu.Unlock()
	if !already {
		f.emit(chat.Event{Type: chat.EvJoined, Buffer: channel})
		f.emit(chat.Event{Type: chat.EvPeers, Buffer: channel, Count: n})
		f.emit(chat.Event{Type: chat.EvNotice, Buffer: channel, Text: "joined " + channel})
	}
	return nil
}

// Create implements chat.Backend.
func (f *FakeBackend) Create(ctx context.Context, channel string) (string, error) {
	var b [8]byte
	_, _ = rand.Read(b[:])
	secret := hex.EncodeToString(b[:])
	if err := f.Join(ctx, channel, secret); err != nil {
		return "", err
	}
	return f.link(channel, secret), nil
}

func (f *FakeBackend) link(channel, secret string) string {
	l := "meshirc://join/" + strings.TrimPrefix(channel, "#")
	if secret != "" {
		l += "?k=" + secret + "&p=" + FakeSelfID
	} else {
		l += "?p=" + FakeSelfID
	}
	return l
}

// JoinLink implements chat.Backend (minimal parser, enough for the demo).
func (f *FakeBackend) JoinLink(ctx context.Context, link string) error {
	rest, ok := strings.CutPrefix(link, "meshirc://join/")
	if !ok {
		return errors.New("bad invite link")
	}
	name, query, _ := strings.Cut(rest, "?")
	secret := ""
	for _, kv := range strings.Split(query, "&") {
		if v, ok := strings.CutPrefix(kv, "k="); ok {
			secret = v
		}
	}
	if name == "" {
		return errors.New("bad invite link: no channel")
	}
	return f.Join(ctx, "#"+name, secret)
}

// Part implements chat.Backend.
func (f *FakeBackend) Part(channel string) error {
	f.mu.Lock()
	f.record("Part %s", channel)
	_, ok := f.channels[channel]
	delete(f.channels, channel)
	f.mu.Unlock()
	if !ok {
		return fmt.Errorf("not in %s", channel)
	}
	f.emit(chat.Event{Type: chat.EvParted, Buffer: channel})
	return nil
}

// Channels implements chat.Backend.
func (f *FakeBackend) Channels() []model.Channel {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]model.Channel, 0, len(f.channels))
	for _, c := range f.channels {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].JoinedAt.Before(out[j].JoinedAt) })
	return out
}

// InviteLink implements chat.Backend.
func (f *FakeBackend) InviteLink(channel string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.channels[channel]
	if !ok {
		return "", fmt.Errorf("not in %s", channel)
	}
	return f.link(channel, c.Secret), nil
}

func (f *FakeBackend) resolve(target string) (string, error) {
	return f.resolveLocked(target)
}

// Invite implements chat.Backend.
func (f *FakeBackend) Invite(ctx context.Context, target, channel string) (string, error) {
	link, err := f.InviteLink(channel)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(target, "age1") {
		return link, nil
	}
	if card, ok := strings.CutPrefix(target, "meshirc://id/"); ok { // delivered by DM, like chat
		target, _, _ = strings.Cut(card, "?")
	}
	_, err = f.Msg(ctx, target, link)
	return "", err
}

// IDCard implements chat.Backend.
func (f *FakeBackend) IDCard() string {
	return "meshirc://id/" + f.SelfID() + "?age=age1fakefakefake"
}

// Send implements chat.Backend.
func (f *FakeBackend) Send(ctx context.Context, buffer, kind, text string) error {
	f.mu.Lock()
	f.record("Send %s %s %s", buffer, kind, text)
	if kind == model.KindBlock {
		var err error
		if text, err = model.CheckBlock(text); err != nil {
			f.mu.Unlock()
			return err
		}
	}
	if strings.HasPrefix(buffer, "#") {
		if _, ok := f.channels[buffer]; !ok {
			f.mu.Unlock()
			return fmt.Errorf("not in %s", buffer)
		}
	}
	m := f.store(model.Message{Buffer: buffer, Author: FakeSelfID, Nick: f.nick, Kind: kind, Text: text, Mine: true})
	f.mu.Unlock()
	f.emit(chat.Event{Type: chat.EvMessage, Buffer: buffer, Msg: &m})
	return nil
}

// Reply implements chat.Backend.
func (f *FakeBackend) Reply(ctx context.Context, buffer, msgID, text string) error {
	f.mu.Lock()
	f.record("Reply %s %s %s", buffer, msgID, text)
	if !strings.HasPrefix(buffer, "#") {
		f.mu.Unlock()
		return errors.New("replies work in channels only")
	}
	if _, ok := f.channels[buffer]; !ok {
		f.mu.Unlock()
		return fmt.Errorf("not in %s", buffer)
	}
	var q *model.Quote
	for _, m := range f.msgs[buffer] {
		if m.ID == msgID {
			q = &model.Quote{Author: m.Author, Nick: m.Nick, Kind: m.Kind, Text: m.Text}
		}
	}
	if q == nil {
		f.mu.Unlock()
		return errors.New("no such message to reply to")
	}
	m := f.store(model.Message{Buffer: buffer, Author: FakeSelfID, Nick: f.nick, Kind: model.KindText,
		Text: text, Mine: true, Reply: msgID, Quote: q})
	f.mu.Unlock()
	f.emit(chat.Event{Type: chat.EvMessage, Buffer: buffer, Msg: &m})
	return nil
}

// Msg implements chat.Backend.
func (f *FakeBackend) Msg(ctx context.Context, target, text string) (string, error) {
	f.mu.Lock()
	id, err := f.resolve(target)
	if err != nil {
		f.mu.Unlock()
		return "", err
	}
	buf := model.DMBuffer(id)
	f.record("Msg %s %s", id, text)
	m := f.store(model.Message{Buffer: buf, Author: FakeSelfID, Nick: f.nick, Kind: model.KindText, Text: text, Mine: true})
	nick := f.nicks[id]
	f.mu.Unlock()
	f.emit(chat.Event{Type: chat.EvDMOpened, Buffer: buf, Text: nick})
	f.emit(chat.Event{Type: chat.EvMessage, Buffer: buf, Msg: &m})
	return buf, nil
}

// Share implements chat.Backend.
func (f *FakeBackend) Share(ctx context.Context, buffer, path string) error {
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	if st.IsDir() {
		return fmt.Errorf("%s is a directory", path)
	}
	f.mu.Lock()
	f.record("Share %s %s", buffer, path)
	m := f.store(model.Message{Buffer: buffer, Author: FakeSelfID, Nick: f.nick, Kind: model.KindFile,
		File: &model.FileRef{CID: fakeCID(), Name: st.Name(), Size: st.Size()}, Mine: true})
	f.xferID++
	x := chat.Transfer{ID: f.xferID, Upload: true, CID: m.File.CID, Name: st.Name(), State: chat.XferDone,
		Done: st.Size(), Total: st.Size(), Path: path}
	if abs, err := filepath.Abs(path); err == nil {
		x.Path = abs
	}
	f.mu.Unlock()
	f.emit(chat.Event{Type: chat.EvMessage, Buffer: buffer, Msg: &m})
	f.emit(chat.Event{Type: chat.EvTransfer, Buffer: buffer, Xfer: &x,
		Text: fmt.Sprintf("shared %s (%s) %s", x.Name, humanSize(x.Total), x.CID)})
	return nil
}

func fakeCID() string {
	var b [20]byte
	_, _ = rand.Read(b[:])
	return "bafybei" + hex.EncodeToString(b[:])
}

// Get implements chat.Backend: finds the file by CID prefix, reports fake
// progress via EvTransfer and writes a zero-filled file of the right size.
func (f *FakeBackend) Get(ctx context.Context, buffer, cidOrPrefix, dir string) error {
	f.mu.Lock()
	f.record("Get %s %s %s", buffer, cidOrPrefix, dir)
	var found []model.Message
	for _, m := range f.msgs[buffer] {
		if m.File != nil && strings.HasPrefix(m.File.CID, cidOrPrefix) {
			found = append(found, m)
		}
	}
	f.mu.Unlock()
	if len(found) == 0 {
		return fmt.Errorf("no file %q in this buffer", cidOrPrefix)
	}
	if len(found) > 1 && found[0].File.CID != found[len(found)-1].File.CID {
		return fmt.Errorf("ambiguous prefix %q", cidOrPrefix)
	}
	file := *found[len(found)-1].File
	f.mu.Lock()
	if dir == "" {
		dir = f.DownloadDir
	}
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "meshirc-demo")
	}
	step := f.XferStep
	if step <= 0 {
		step = 150 * time.Millisecond
	}
	f.xferID++
	x := chat.Transfer{ID: f.xferID, CID: file.CID, Name: file.Name, Total: file.Size}
	getErr := f.GetErr
	f.mu.Unlock()
	go func() {
		for i, p := range []int{0, 25, 50, 75} {
			if i > 0 {
				select {
				case <-time.After(step):
				case <-f.closed:
					return
				}
			}
			x.Done = file.Size * int64(p) / 100
			if getErr != nil && p > 0 {
				x.State, x.Err = chat.XferFailed, getErr.Error()
				f.emit(chat.Event{Type: chat.EvError, Buffer: buffer, Xfer: &x,
					Text: fmt.Sprintf("download of %s failed: %v", file.Name, getErr)})
				return
			}
			xx := x
			f.emit(chat.Event{Type: chat.EvTransfer, Buffer: buffer, Xfer: &xx,
				Text: fmt.Sprintf("downloading %s: %d%%", file.Name, p)})
		}
		path, err := fakeSave(dir, file)
		if err != nil {
			x.State, x.Err = chat.XferFailed, err.Error()
			f.emit(chat.Event{Type: chat.EvError, Buffer: buffer, Xfer: &x,
				Text: fmt.Sprintf("download of %s failed: %v", file.Name, err)})
			return
		}
		x.State, x.Done, x.Path = chat.XferDone, file.Size, path
		f.emit(chat.Event{Type: chat.EvTransfer, Buffer: buffer, Xfer: &x,
			Text: fmt.Sprintf("saved %s (%s)", path, humanSize(file.Size))})
	}()
	return nil
}

// fakeSave creates dir/name ("name (1).ext", ... if taken) as a
// zero-filled sparse file of the file's size.
func fakeSave(dir string, ref model.FileRef) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	name := filepath.Base(filepath.Clean("/" + ref.Name))
	ext := filepath.Ext(name)
	for i := 0; i < 1000; i++ {
		p := filepath.Join(dir, name)
		if i > 0 {
			p = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), i, ext))
		}
		out, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		err = out.Truncate(ref.Size)
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		return p, err
	}
	return "", errors.New("too many files with the same name")
}

// History implements chat.Backend.
func (f *FakeBackend) History(buffer string, limit int, before model.Cursor) ([]model.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	all := f.visibleLocked(append([]model.Message(nil), f.msgs[buffer]...))
	sort.SliceStable(all, func(i, j int) bool { return all[i].Cursor().Compare(all[j].Cursor()) < 0 })
	if !before.IsZero() {
		n := 0
		for _, m := range all {
			if m.Cursor().Compare(before) < 0 {
				all[n] = m
				n++
			}
		}
		all = all[:n]
	}
	if limit > 0 && len(all) > limit {
		all = all[len(all)-limit:]
	}
	return all, nil
}

// Files implements chat.Backend.
func (f *FakeBackend) Files(buffer string) ([]model.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	bufs := []string{buffer}
	if buffer == "" {
		bufs = bufs[:0]
		for b := range f.msgs {
			bufs = append(bufs, b)
		}
		sort.Strings(bufs)
	}
	var out []model.Message
	for _, b := range bufs {
		var ms []model.Message
		for _, m := range f.msgs[b] {
			if m.Kind == model.KindFile && m.File != nil && m.File.CID != "" {
				ms = append(ms, m)
			}
		}
		sort.SliceStable(ms, func(i, j int) bool { return ms[i].Cursor().Compare(ms[j].Cursor()) < 0 })
		out = append(out, f.visibleLocked(ms)...)
	}
	return out, nil
}

// Who implements chat.Backend.
func (f *FakeBackend) Who(channel string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.channels[channel]; !ok {
		return nil
	}
	out := []string{displayNick(f.nick, FakeSelfID)}
	for _, id := range f.members[channel] {
		out = append(out, displayNick(f.nicks[id], id))
	}
	return out
}

// NickOf implements chat.Backend.
func (f *FakeBackend) NickOf(peerID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if n, ok := f.nicks[peerID]; ok {
		return displayNick(n, peerID)
	}
	return shortID(peerID)
}

// Close implements chat.Backend.
func (f *FakeBackend) Close() error {
	f.once.Do(func() {
		f.mu.Lock()
		f.Closed = true
		f.mu.Unlock()
		close(f.closed)
	})
	return nil
}

// IsClosed reports whether Close was called.
func (f *FakeBackend) IsClosed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Closed
}

// SetupDemo joins #demo (with alice and bob, plus n history messages) and
// #random, and emits the corresponding events.
func (f *FakeBackend) SetupDemo(n int) {
	f.mu.Lock()
	f.members["#demo"] = []string{FakeAliceID, FakeBobID}
	start := time.Now().Add(-time.Duration(n) * time.Minute)
	f.demoTopic(start)
	for i := 0; i < n; i++ {
		id, nick := FakeAliceID, "alice"
		if i%3 == 1 {
			id, nick = FakeBobID, "bob"
		}
		f.store(model.Message{Buffer: "#demo", Author: id, Nick: nick, Kind: model.KindText,
			TS: start.Add(time.Duration(i) * time.Minute), Text: fmt.Sprintf("history line %d: %s", i, demoLines[i%len(demoLines)])})
	}
	f.mu.Unlock()
	_ = f.Join(context.Background(), "#demo", "")
	_ = f.Join(context.Background(), "#random", "demo-secret")
	f.emitNet()
	f.emit(chat.Event{Type: chat.EvNotice, Text: "fake backend: no network, peers are simulated"})
}

var demoLines = []string{
	"anyone tried the new relay setup?",
	"works for me behind NAT, hole punching took ~5s",
	"the merkle log sync is surprisingly quick",
	"I'll share the slides in a minute",
	"what's the max file size for auto-download? 50 MB right?",
	"yes, larger files only on /get",
	"this is a deliberately long line to show soft wrapping in the timeline: lorem ipsum dolor sit amet, consectetur adipiscing elit, sed do eiusmod tempor incididunt ut labore et dolore magna aliqua",
	"brb coffee",
	"relay docs: https://docs.libp2p.io/concepts/nat/circuit-relay/ (the v2 part)",
	"run `go run ./internal/tui/demo -every 1s` to see it move",
}

func randN(n int) int {
	v, _ := rand.Int(rand.Reader, big.NewInt(int64(n)))
	return int(v.Int64())
}

// Simulate makes alice and bob chat in #demo every interval (with the
// occasional action, file, DM and mention) until Close.
func (f *FakeBackend) Simulate(interval time.Duration) {
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for i := 0; ; i++ {
			select {
			case <-f.closed:
				return
			case <-t.C:
			}
			if i == 3 { // once: alice's nick taken by another key
				f.SpoofAlice("#demo")
				continue
			}
			id, nick := FakeAliceID, "alice"
			if randN(2) == 0 {
				id, nick = FakeBobID, "bob"
			}
			m := model.Message{Buffer: "#demo", Author: id, Nick: nick, Kind: model.KindText}
			switch i % 7 {
			case 2:
				m.Kind, m.Text = model.KindAction, "stretches"
			case 4:
				m.Kind = model.KindFile
				m.File = &model.FileRef{CID: fakeCID(), Name: "slides.pdf", Size: int64(100000 + randN(5000000))}
			case 5:
				m.Text = "hey " + f.Nick() + ", are you around?"
			case 6:
				m.Buffer = model.DMBuffer(id)
				m.Text = "psst, a private hello from " + nick
				if i == 13 { // once: an invite to accept with /accept or a click
					m.Kind, m.Text = model.KindInvite, "meshirc://join/badboys?k=demosecret"
				}
				f.emit(chat.Event{Type: chat.EvDMOpened, Buffer: m.Buffer, Text: nick})
			default:
				m.Text = demoLines[randN(len(demoLines))]
			}
			f.Inject(m)
		}
	}()
}
