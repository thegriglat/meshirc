// Package chat is the core: it ties node, mlog, store and crypto together
// into channels, DMs and file sharing, and implements Backend for the UI.
//
// # Architecture
//
// Client owns these goroutines (all stopped and waited for by Close):
//
//   - dmLoop: reads node.Direct() and turns direct messages into events.
//   - peersLoop (status.go): on node change events (connect, disconnect,
//     identify, topic join/leave; debounced) and every PeersInterval emits
//     EvPeers for channels whose topic peer count changed and for the network
//     state, and EvPresence when a known peer goes on- or offline.
//   - per channel: readLoop (topic messages, PeerJoins, periodic heads
//     announce) and at most one syncWorker at a time (heads received while a
//     sync runs are merged into one pending set).
//   - background jobs (Share, Get, auto-fetch, connect-to-inviter) run in
//     the Client's group so Close waits for them.
//
// Locking: c.mu guards the channel map, own nick, the nick cache and the
// set of opened DM buffers. It is never held while doing network or store
// I/O or while emitting events. Each channel has its own small mutex for
// sync bookkeeping. Events are delivered through a buffered channel; emit
// blocks while the buffer is full (backpressure) but gives up once the
// Client is closed, and the channel is closed last in Close.
package chat

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/thegriglat/meshirc/internal/keys"
	"github.com/thegriglat/meshirc/internal/model"
	"github.com/thegriglat/meshirc/internal/node"
	"github.com/thegriglat/meshirc/internal/store"
)

var _ Backend = (*Client)(nil)

// Defaults for Options.
const (
	DefaultAutoFetchMax  = 50 << 20
	DefaultHeadsInterval = 60 * time.Second
	DefaultPeersInterval = 15 * time.Second // safety net; changes are event-driven (status.go)
	// HistoryDepth bounds how many entries back a heads sync walks.
	HistoryDepth = 500
	// MaxNickLen is the maximum nick length in runes.
	MaxNickLen = 32
	// MaxTextLen is the maximum length of a message text in bytes.
	MaxTextLen = 16 << 10
	// SettingNick is the store setting key holding the own nick.
	SettingNick = "nick"

	eventBuffer = 1024
)

// ErrClosed is returned by methods called after Close.
var ErrClosed = errors.New("chat: client closed")

// Options configures a Client.
type Options struct {
	Node  *node.Node
	Store *store.Store
	Keys  *keys.Identity
	// Nick is the own nick. "" = the one persisted in Store, else "anon".
	// A non-empty value is validated and persisted.
	Nick string
	// DownloadDir is the default directory for Get, unless the downloads
	// setting (/set downloads) is set.
	DownloadDir string
	// DownloadDirFixed: DownloadDir was given explicitly (--downloads) and
	// takes precedence over the downloads setting.
	DownloadDirFixed bool
	// AutoFetchMax: files up to this size (bytes) shared in joined channels
	// are fetched in the background so their blocks are stored locally.
	// 0 = DefaultAutoFetchMax, negative = disabled. The autofetch setting
	// (/set autofetch, MB) overrides it.
	AutoFetchMax int64
	// HeadsInterval is how often heads are announced in each channel.
	// 0 = DefaultHeadsInterval.
	HeadsInterval time.Duration
	// PeersInterval is how often peer counts are checked. 0 = default.
	PeersInterval time.Duration
	// Logf receives debug logs. nil = discard.
	Logf func(format string, args ...any)

	// presenceGrace overrides DefaultPresenceGrace (tests).
	presenceGrace time.Duration

	// onAutoFetch is a test hook called when an auto-fetch finishes.
	onAutoFetch func(cid string, err error)
}

// Client implements Backend on top of a node.Node and a store.Store.
type Client struct {
	n       *node.Node
	st      *store.Store
	keys    *keys.Identity
	self    peer.ID
	selfStr string
	ageRcpt string
	idCard  string
	opts    Options
	logf    func(format string, args ...any)

	ctx    context.Context
	cancel context.CancelFunc
	bg     group // background jobs + client loops

	evMu     sync.RWMutex
	evClosed bool
	events   chan Event

	closeOnce sync.Once
	peersKick chan struct{}

	mu       sync.Mutex
	closed   bool
	nick     string
	chans    map[string]*channel // key: lowercased name
	nicks    map[string]string   // peer ID → last known nick
	dmOpened map[string]bool     // DM buffers announced with EvDMOpened
	away     awayState           // own and peers' away state (away.go)
	settings map[string]string   // user settings as stored (settings.go)

	fetchMu      sync.Mutex
	fetching     map[string]bool // auto-fetch in flight by CID
	droppedFiles map[string]bool // files retracted this session (see dropFile)
	fetchSem     chan struct{}
}

// New creates a Client, re-joins the persisted channels and starts the
// background loops. The node and store stay owned by the caller and must
// be closed after Client.Close.
func New(ctx context.Context, opts Options) (*Client, error) {
	if opts.Node == nil || opts.Store == nil || opts.Keys == nil {
		return nil, errors.New("chat: Node, Store and Keys are required")
	}
	if opts.AutoFetchMax == 0 {
		opts.AutoFetchMax = DefaultAutoFetchMax
	}
	if opts.HeadsInterval <= 0 {
		opts.HeadsInterval = DefaultHeadsInterval
	}
	if opts.PeersInterval <= 0 {
		opts.PeersInterval = DefaultPeersInterval
	}
	logf := opts.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	nick := opts.Nick
	if nick != "" {
		if err := ValidNick(nick); err != nil {
			return nil, err
		}
		if err := opts.Store.SetSetting(SettingNick, nick); err != nil {
			return nil, fmt.Errorf("chat: save nick: %w", err)
		}
	} else {
		stored, err := opts.Store.Setting(SettingNick)
		if err != nil {
			return nil, fmt.Errorf("chat: load nick: %w", err)
		}
		nick = stored
		if ValidNick(nick) != nil {
			nick = "anon"
		}
	}
	nicks, err := opts.Store.Nicks()
	if err != nil {
		return nil, fmt.Errorf("chat: load nicks: %w", err)
	}

	cctx, cancel := context.WithCancel(context.Background())
	c := &Client{
		n:         opts.Node,
		st:        opts.Store,
		keys:      opts.Keys,
		self:      opts.Node.ID(),
		selfStr:   opts.Node.ID().String(),
		ageRcpt:   opts.Keys.Recipient(),
		opts:      opts,
		logf:      logf,
		ctx:       cctx,
		cancel:    cancel,
		events:    make(chan Event, eventBuffer),
		peersKick: make(chan struct{}, 1),
		nick:      nick,
		chans:     map[string]*channel{},
		nicks:     nicks,
		dmOpened:  map[string]bool{},
		fetching:  map[string]bool{},
		fetchSem:  make(chan struct{}, 2),
	}
	c.idCard = keys.IDCard(c.selfStr, c.ageRcpt)
	if err := c.loadSettings(); err != nil {
		cancel()
		return nil, err
	}

	c.bg.Go(c.dmLoop)
	c.bg.Go(c.peersLoop)

	saved, err := opts.Store.Channels()
	if err != nil {
		c.Close()
		return nil, fmt.Errorf("chat: load channels: %w", err)
	}
	for _, ch := range saved {
		if err := c.join(ctx, ch.Name, ch.Secret, ch.JoinedAt); err != nil {
			c.emit(Event{Type: EvError, Text: fmt.Sprintf("rejoin %s: %v", ch.Name, err)})
		}
	}
	return c, nil
}

// --- events ---

// Events implements Backend. The channel is closed by Close.
func (c *Client) Events() <-chan Event { return c.events }

// emit delivers ev, blocking while the buffer is full, unless the client is
// closed. Never call it with c.mu held.
func (c *Client) emit(ev Event) {
	c.evMu.RLock()
	defer c.evMu.RUnlock()
	if c.evClosed {
		return
	}
	select {
	case c.events <- ev:
	case <-c.ctx.Done():
	}
}

func (c *Client) notice(buffer, format string, args ...any) {
	c.emit(Event{Type: EvNotice, Buffer: buffer, Text: fmt.Sprintf(format, args...)})
}

func (c *Client) errorf(buffer, format string, args ...any) {
	c.emit(Event{Type: EvError, Buffer: buffer, Text: fmt.Sprintf(format, args...)})
}

// --- identity / nicks ---

// Nick implements Backend.
func (c *Client) Nick() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.nick
}

// SelfID implements Backend.
func (c *Client) SelfID() string { return c.selfStr }

// IDCard implements Backend.
func (c *Client) IDCard() string { return c.idCard }

// SetNick implements Backend.
func (c *Client) SetNick(nick string) error {
	if err := ValidNick(nick); err != nil {
		return err
	}
	if c.isClosed() {
		return ErrClosed
	}
	if err := c.st.SetSetting(SettingNick, nick); err != nil {
		return fmt.Errorf("chat: save nick: %w", err)
	}
	c.mu.Lock()
	c.nick = nick
	c.mu.Unlock()
	c.emit(Event{Type: EvNick, Text: nick})
	return nil
}

// NickOf implements Backend: the bare last known nick, "" if unknown.
func (c *Client) NickOf(peerID string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if peerID == c.selfStr {
		return c.nick
	}
	return c.nicks[peerID]
}

// displayNick renders "nick·abcd" from the nick cache.
func (c *Client) displayNick(peerID string) string {
	n := c.NickOf(peerID)
	if n == "" {
		n = "?"
	}
	return n + "·" + shortID(peerID)
}

// seen records that author used nick (and announced age recipient rcpt).
func (c *Client) seen(author, nick, rcpt string, ts time.Time) {
	if author == c.selfStr {
		return
	}
	if nick != "" {
		if err := c.st.SeenNick(author, nick, ts); err != nil {
			c.logf("chat: seen nick: %v", err)
		} else if cur, err := c.st.NickOf(author); err == nil && cur != "" {
			c.mu.Lock()
			c.nicks[author] = cur
			c.mu.Unlock()
		}
	}
	if rcpt != "" && keys.ValidRecipient(rcpt) {
		if err := c.st.SetPeerAge(author, rcpt); err != nil {
			c.logf("chat: set peer age: %v", err)
		}
	}
}

// resolvePeer turns a nick ("nick" or "nick·abcd") or peer ID into a peer ID.
func (c *Client) resolvePeer(target string) (peer.ID, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return "", errors.New("empty target")
	}
	if id, err := peer.Decode(target); err == nil {
		if id == c.self {
			return "", errors.New("that is you")
		}
		return id, nil
	}
	nick, suffix := target, ""
	if i := strings.LastIndex(target, "·"); i >= 0 {
		nick, suffix = target[:i], target[i+len("·"):]
	}
	ids, err := c.st.PeersByNick(nick)
	if err != nil {
		return "", err
	}
	var cands []string
	for _, id := range ids {
		if id == c.selfStr || (suffix != "" && !strings.HasSuffix(id, suffix)) {
			continue
		}
		cands = append(cands, id)
	}
	switch len(cands) {
	case 0:
		return "", fmt.Errorf("unknown nick %q", target)
	case 1:
		return peer.Decode(cands[0])
	}
	shown := make([]string, len(cands))
	for i, id := range cands {
		shown[i] = c.displayNick(id)
	}
	return "", fmt.Errorf("ambiguous nick %q: %s (use nick·abcd or the peer ID)", target, strings.Join(shown, ", "))
}

// --- history ---

// History implements Backend.
func (c *Client) History(buffer string, limit int, before model.Cursor) ([]model.Message, error) {
	if ch := c.channel(buffer); ch != nil {
		buffer = ch.name
	}
	return c.st.Messages(buffer, limit, before)
}

// Files implements Backend.
func (c *Client) Files(buffer string) ([]model.Message, error) {
	if ch := c.channel(buffer); ch != nil {
		buffer = ch.name
	}
	return c.st.Files(buffer)
}

// --- lifecycle ---

func (c *Client) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

// Close implements Backend: it leaves all topics (channels stay persisted),
// stops every goroutine and finally closes the events channel. The node and
// store are not closed.
func (c *Client) Close() error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		chans := make([]*channel, 0, len(c.chans))
		for _, ch := range c.chans {
			chans = append(chans, ch)
		}
		c.mu.Unlock()
		c.cancel()
		for _, ch := range chans {
			ch.stop()
		}
		c.bg.Wait()
		c.evMu.Lock()
		c.evClosed = true
		close(c.events)
		c.evMu.Unlock()
	})
	return nil
}

// --- helpers ---

// group is a WaitGroup that refuses new goroutines once closed.
type group struct {
	mu     sync.Mutex
	closed bool
	wg     sync.WaitGroup
}

// Go runs f in a goroutine unless the group is closed.
func (g *group) Go(f func()) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return false
	}
	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		f()
	}()
	return true
}

// Wait closes the group and waits for running goroutines.
func (g *group) Wait() {
	g.mu.Lock()
	g.closed = true
	g.mu.Unlock()
	g.wg.Wait()
}

func shortID(id string) string {
	if len(id) <= 4 {
		return id
	}
	return id[len(id)-4:]
}

// ValidNick checks a nick: 1..32 runes, no whitespace, control characters
// or '·' (used as the nick·abcd separator).
func ValidNick(nick string) error {
	if nick == "" {
		return errors.New("empty nick")
	}
	if !utf8.ValidString(nick) {
		return errors.New("nick is not valid UTF-8")
	}
	if utf8.RuneCountInString(nick) > MaxNickLen {
		return fmt.Errorf("nick longer than %d characters", MaxNickLen)
	}
	for _, r := range nick {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == '·' || r == utf8.RuneError {
			return fmt.Errorf("invalid character %q in nick", r)
		}
	}
	return nil
}

// cleanNick makes a nick received from the network safe to store.
func cleanNick(nick string) string {
	if ValidNick(nick) == nil {
		return nick
	}
	var b strings.Builder
	n := 0
	for _, r := range strings.ToValidUTF8(nick, "") {
		if n == MaxNickLen {
			break
		}
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == '·' {
			r = '_'
		}
		b.WriteRune(r)
		n++
	}
	if b.Len() == 0 {
		return "anon"
	}
	return b.String()
}

// sortedChannels returns the joined channels ordered by JoinedAt.
func (c *Client) sortedChannels() []*channel {
	c.mu.Lock()
	out := make([]*channel, 0, len(c.chans))
	for _, ch := range c.chans {
		out = append(out, ch)
	}
	c.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if !out[i].joinedAt.Equal(out[j].joinedAt) {
			return out[i].joinedAt.Before(out[j].joinedAt)
		}
		return out[i].name < out[j].name
	})
	return out
}

// StdLogf returns a Logf writing to l (for Options.Logf).
func StdLogf(l *log.Logger) func(string, ...any) {
	return func(format string, args ...any) { l.Printf(format, args...) }
}
