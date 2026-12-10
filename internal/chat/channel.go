package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ipfs/go-cid"

	"github.com/thegriglat/meshirc/internal/crypto"
	"github.com/thegriglat/meshirc/internal/invite"
	"github.com/thegriglat/meshirc/internal/keys"
	"github.com/thegriglat/meshirc/internal/mlog"
	"github.com/thegriglat/meshirc/internal/model"
	"github.com/thegriglat/meshirc/internal/node"
	"github.com/thegriglat/meshirc/internal/store"
)

// Topic envelope types.
const (
	envEntry = "entry"
	envHeads = "heads"
)

// maxAnnouncedHeads bounds how many heads of a received announce are used.
const maxAnnouncedHeads = 64

// Timeouts for log operations.
const (
	ingestTimeout   = 30 * time.Second
	syncTimeout     = 2 * time.Minute
	publishTimeout  = 10 * time.Second
	reannounceDelay = 2 * time.Second
)

// envelope is the JSON message published on a channel topic:
// {"t":"entry","b":"<base64 raw entry block>","p":"<base64 payload block>"}
// or {"t":"heads","h":[cids]}. p is the entry's payload (absent for
// tombstones), sent along so receivers need no bitswap round-trip.
type envelope struct {
	T string   `json:"t"`
	B []byte   `json:"b,omitempty"`
	P []byte   `json:"p,omitempty"`
	H []string `json:"h,omitempty"`
}

// channel is one joined channel.
type channel struct {
	c        *Client
	name     string // as joined (display / buffer name)
	secret   string
	keys     crypto.ChannelKeys
	topic    node.Topic
	log      *mlog.Log
	joinedAt time.Time

	ctx      context.Context
	cancel   context.CancelFunc
	g        group
	stopOnce sync.Once

	syncMu      sync.Mutex
	syncRunning bool
	pending     map[cid.Cid]struct{}

	// Key epochs (epochs.go). keyMu also serialises "remember an entry of
	// an unknown epoch" with "learn that epoch's key".
	keyMu    sync.Mutex
	epochs   map[uint64][]epochKey // epoch → keys sorted by secret; 0 = channel secret
	maxEpoch uint64
	lockout  uint64 // newest epoch announced without a key for us (0 = none)

	subjMu sync.Mutex     // serialises topic updates (topic.go)
	subj   *model.Message // current topic, nil = never set
}

// normalizeChannel adds a missing '#' and validates the name.
func normalizeChannel(name string) (string, error) {
	name = strings.TrimSpace(name)
	if !strings.HasPrefix(name, "#") {
		name = "#" + name
	}
	if err := invite.ValidChannel(name); err != nil {
		return "", errors.New(strings.TrimPrefix(err.Error(), "invite: "))
	}
	return name, nil
}

func chanKey(name string) string { return strings.ToLower(name) }

// channel returns the joined channel called name (case-insensitive) or nil.
func (c *Client) channel(name string) *channel {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.chans[chanKey(name)]
}

// Join implements Backend.
//
// A non-empty secret must be a generated one (crypto.CheckSecret); weak
// secrets of channels joined before that rule still work through links and
// on restart, which do not come through here.
func (c *Client) Join(ctx context.Context, channel, secret string) error {
	if secret != "" {
		if err := crypto.CheckSecret(secret); err != nil {
			return err
		}
	}
	return c.join(ctx, channel, secret, time.Time{})
}

func (c *Client) join(ctx context.Context, name, secret string, joinedAt time.Time) error {
	name, err := normalizeChannel(name)
	if err != nil {
		return err
	}
	key := chanKey(name)

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return ErrClosed
	}
	if ch, ok := c.chans[key]; ok {
		c.mu.Unlock()
		if ch.secret != secret {
			return fmt.Errorf("already in %s with a different key (/part it first)", ch.name)
		}
		c.emit(Event{Type: EvJoined, Buffer: ch.name})
		return nil
	}
	c.mu.Unlock()

	ck := crypto.DeriveChannelKeys(name, secret)
	l, err := mlog.Open(ck.Topic, c.n.Blocks(), c.st, c.n.PrivKey())
	if err != nil {
		return fmt.Errorf("open log of %s: %w", name, err)
	}
	if joinedAt.IsZero() {
		joinedAt = time.Now().UTC()
	}
	ctx2, cancel := context.WithCancel(c.ctx)
	ch := &channel{
		c: c, name: name, secret: secret, keys: ck, log: l, joinedAt: joinedAt,
		ctx: ctx2, cancel: cancel, pending: map[cid.Cid]struct{}{},
	}
	if err := ch.loadKeys(); err != nil {
		cancel()
		return fmt.Errorf("load keys of %s: %w", name, err)
	}
	ch.loadTopic()

	// Insert under c.mu, joining the topic there too so that two concurrent
	// joins of the same channel cannot both subscribe.
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		cancel()
		return ErrClosed
	}
	if other, ok := c.chans[key]; ok {
		c.mu.Unlock()
		cancel()
		if other.secret != secret {
			return fmt.Errorf("already in %s with a different key (/part it first)", other.name)
		}
		c.emit(Event{Type: EvJoined, Buffer: other.name})
		return nil
	}
	t, err := c.n.Join(ck.Topic)
	if err != nil {
		c.mu.Unlock()
		cancel()
		return fmt.Errorf("join topic of %s: %w", name, err)
	}
	ch.topic = t
	c.chans[key] = ch
	c.mu.Unlock()

	if err := c.st.SaveChannel(model.Channel{Name: name, Secret: secret, JoinedAt: joinedAt}); err != nil {
		c.logf("chat: save channel %s: %v", name, err)
	}
	ch.g.Go(ch.readLoop)
	c.n.Rendezvous(ch.ctx, ck.Topic, ck.Rendezvous)
	c.emit(Event{Type: EvJoined, Buffer: name})
	c.kickPeers()
	return nil
}

// stop leaves the topic and waits for the channel goroutines.
func (ch *channel) stop() {
	ch.stopOnce.Do(func() {
		ch.cancel()
		ch.g.Wait()
		_ = ch.topic.Close()
	})
}

// Part implements Backend. The channel's cached history is kept.
func (c *Client) Part(channel string) error {
	c.mu.Lock()
	ch, ok := c.chans[chanKey(channel)]
	if ok {
		delete(c.chans, chanKey(channel))
	}
	c.mu.Unlock()
	if !ok {
		return fmt.Errorf("not in %s", channel)
	}
	ch.stop()
	if err := c.st.DeleteChannel(ch.name); err != nil {
		c.logf("chat: delete channel %s: %v", ch.name, err)
	}
	c.emit(Event{Type: EvParted, Buffer: ch.name})
	c.kickPeers()
	return nil
}

// Channels implements Backend.
func (c *Client) Channels() []model.Channel {
	chans := c.sortedChannels()
	out := make([]model.Channel, len(chans))
	for i, ch := range chans {
		out[i] = model.Channel{Name: ch.name, Secret: ch.secret, JoinedAt: ch.joinedAt}
	}
	return out
}

// InviteLink implements Backend: a plain (k=) link with the own peer ID and,
// after a rekey, the current key epoch (n=, x=).
func (c *Client) InviteLink(channel string) (string, error) {
	ch := c.channel(channel)
	if ch == nil {
		return "", fmt.Errorf("not in %s", channel)
	}
	return ch.plainInvite().String(), nil
}

// plainInvite is the k= invite of the channel at its current key epoch.
func (ch *channel) plainInvite() invite.Invite {
	inv := invite.Invite{Channel: ch.name, Secret: ch.secret, Inviter: ch.c.selfStr}
	if cur := ch.current(); cur.epoch > 0 {
		inv.Epoch, inv.EpochKey = cur.epoch, cur.secret
	}
	return inv
}

// joinSecret is what an addressed invite seals (see invite.JoinSecret).
func (ch *channel) joinSecret() string {
	cur := ch.current()
	return invite.JoinSecret(ch.secret, cur.epoch, cur.secret)
}

// Create implements Backend.
func (c *Client) Create(ctx context.Context, channel string) (string, error) {
	name, err := normalizeChannel(channel)
	if err != nil {
		return "", err
	}
	if c.channel(name) != nil {
		return "", fmt.Errorf("already in %s", name)
	}
	if err := c.Join(ctx, name, crypto.NewSecret()); err != nil {
		return "", err
	}
	return c.InviteLink(name)
}

// JoinLink implements Backend.
func (c *Client) JoinLink(ctx context.Context, link string) error {
	link = strings.TrimSpace(link)
	if strings.HasPrefix(link, keys.IDCardPrefix) {
		return errors.New("that is an ID card, not an invite: use /invite or /msg with it")
	}
	inv, err := invite.Parse(link)
	if err != nil {
		return err
	}
	secret, epoch, epochKey := inv.Secret, inv.Epoch, inv.EpochKey
	if inv.Sealed != "" {
		opened, err := c.keys.OpenSecret(inv.Sealed)
		if err != nil {
			return errors.New("this invite is addressed to someone else")
		}
		if secret, epoch, epochKey, err = invite.ParseJoinSecret(opened); err != nil {
			return err
		}
	}
	if epoch > maxEpoch {
		return errors.New("invite: bad key epoch")
	}
	if epoch > 0 {
		// Store the current epoch key before joining, so entries of that
		// epoch can be read as soon as the channel runs.
		ek := store.EpochKey{Epoch: epoch, Secret: epochKey}
		if ch := c.channel(inv.Channel); ch != nil && ch.secret == secret {
			ch.learnKey(ek, nil)
		} else if _, err := c.st.AddEpochKey(crypto.DeriveChannelKeys(inv.Channel, secret).Topic, ek); err != nil {
			return err
		}
	}
	if err := c.join(ctx, inv.Channel, secret, time.Time{}); err != nil {
		return err
	}
	if inv.Inviter != "" && inv.Inviter != c.selfStr {
		inviter := inv.Inviter
		c.bg.Go(func() {
			cctx, cancel := context.WithTimeout(c.ctx, time.Minute)
			defer cancel()
			if err := c.n.Connect(cctx, inviter); err != nil {
				c.logf("chat: connect to inviter %s: %v", inviter, err)
			}
		})
	}
	return nil
}

// Who implements Backend: own nick plus the topic peers, "nick·abcd".
func (c *Client) Who(channel string) []string {
	ch := c.channel(channel)
	if ch == nil {
		return nil
	}
	var others []string
	for _, p := range ch.topic.Peers() {
		others = append(others, c.displayNick(p.String()))
	}
	sort.Strings(others)
	return append([]string{c.displayNick(c.selfStr)}, others...)
}

// --- channel goroutines ---

func (ch *channel) readLoop() {
	ticker := time.NewTicker(ch.c.opts.HeadsInterval)
	defer ticker.Stop()
	msgs := ch.topic.Messages()
	joins := ch.topic.PeerJoins()
	var soon <-chan time.Time
	ch.announce()
	for {
		select {
		case <-ch.ctx.Done():
			return
		case m, ok := <-msgs:
			if !ok {
				return
			}
			ch.handle(m)
		case _, ok := <-joins:
			if !ok {
				joins = nil
				continue
			}
			ch.announce()
			// The new peer may not be ready to receive yet: repeat shortly.
			if soon == nil {
				soon = time.After(reannounceDelay)
			}
			ch.c.kickPeers()
		case <-soon:
			soon = nil
			ch.announce()
		case <-ticker.C:
			ch.announce()
		}
	}
}

func (ch *channel) publish(ctx context.Context, env envelope) error {
	data, err := json.Marshal(env)
	if err != nil {
		return err
	}
	return ch.topic.Publish(ctx, data)
}

// announce publishes the current log heads (if any).
func (ch *channel) announce() {
	heads := ch.log.Heads()
	if len(heads) == 0 {
		return
	}
	h := make([]string, len(heads))
	for i, c := range heads {
		h[i] = c.String()
	}
	ctx, cancel := context.WithTimeout(ch.ctx, publishTimeout)
	defer cancel()
	if err := ch.publish(ctx, envelope{T: envHeads, H: h}); err != nil && ch.ctx.Err() == nil {
		ch.c.logf("chat: %s: announce heads: %v", ch.name, err)
	}
}

func (ch *channel) handle(m node.TopicMsg) {
	var env envelope
	if err := json.Unmarshal(m.Data, &env); err != nil {
		return
	}
	switch env.T {
	case envEntry:
		ch.ingest(env.B, env.P)
	case envHeads:
		var heads []cid.Cid
		for _, s := range env.H {
			if len(heads) == maxAnnouncedHeads {
				break
			}
			if c, err := cid.Decode(s); err == nil {
				heads = append(heads, c)
			}
		}
		if len(heads) > 0 {
			ch.requestSync(heads)
		}
	}
}

// ingest stores a broadcast entry block and syncs from it. It is
// log.Ingest with the walk bounded by HistoryDepth, so a fresh joiner does
// not pull the whole history just because a live message arrived.
func (ch *channel) ingest(raw, payload []byte) {
	if len(raw) == 0 || len(raw) > mlog.MaxEntrySize {
		return
	}
	e, err := mlog.Decode(raw)
	if err != nil {
		return // not a valid entry: do not even store it
	}
	if known, err := ch.c.st.IsKnown(ch.log.ID(), e.CID); err != nil || known {
		return // nothing new (and a retracted payload must not come back)
	}
	ctx, cancel := context.WithTimeout(ch.ctx, ingestTimeout)
	defer cancel()
	c, err := ch.c.n.Blocks().Put(ctx, raw)
	if err != nil {
		ch.c.logf("chat: %s: put entry: %v", ch.name, err)
		return
	}
	if len(payload) > 0 {
		_ = ch.log.PutPayload(ctx, e, payload) // a bad one is fetched instead
	}
	entries, err := ch.log.Sync(ctx, []cid.Cid{c}, HistoryDepth)
	if err != nil && ch.ctx.Err() == nil {
		ch.c.logf("chat: %s: ingest: %v", ch.name, err)
	}
	ch.process(entries)
}

// requestSync schedules a heads sync: at most one runs per channel, heads
// arriving meanwhile are merged into one pending batch.
func (ch *channel) requestSync(heads []cid.Cid) {
	ch.syncMu.Lock()
	defer ch.syncMu.Unlock()
	for _, h := range heads {
		ch.pending[h] = struct{}{}
	}
	if ch.syncRunning {
		return
	}
	ch.syncRunning = true
	if !ch.g.Go(ch.syncWorker) {
		ch.syncRunning = false
	}
}

func (ch *channel) syncWorker() {
	for {
		ch.syncMu.Lock()
		if len(ch.pending) == 0 || ch.ctx.Err() != nil {
			ch.syncRunning = false
			ch.syncMu.Unlock()
			return
		}
		heads := make([]cid.Cid, 0, len(ch.pending))
		for h := range ch.pending {
			heads = append(heads, h)
		}
		ch.pending = map[cid.Cid]struct{}{}
		ch.syncMu.Unlock()

		ctx, cancel := context.WithTimeout(ch.ctx, syncTimeout)
		entries, err := ch.log.Sync(ctx, heads, HistoryDepth)
		cancel()
		if err != nil && ch.ctx.Err() == nil {
			ch.c.logf("chat: %s: sync: %v", ch.name, err)
		}
		ch.process(entries)
	}
}

// process handles new log entries: tombstones, rekeys and messages, which
// are decrypted, cached and emitted as EvMessage if not seen before.
// Entries that do not decrypt are skipped (those of a newer, unknown key
// epoch are remembered and handled once its key arrives, see learnKey).
func (ch *channel) process(entries []*mlog.Entry) {
	queue := entries
	for len(queue) > 0 && ch.ctx.Err() == nil {
		e := queue[0]
		queue = queue[1:]
		queue = append(queue, ch.handleEntry(e)...)
	}
}

// handleEntry handles one entry and returns entries that became readable.
func (ch *channel) handleEntry(e *mlog.Entry) []*mlog.Entry {
	author := e.Author.String()
	for _, t := range e.Drop {
		ch.applyTombstone(t.String(), author)
	}
	if e.Dropped || len(e.Body) == 0 {
		return nil
	}
	b, ok := ch.open(e)
	if !ok {
		return nil
	}
	if !ch.mayWrite(e, author) {
		ch.c.logf("chat: %s: dropped entry %s of epoch %d from %s, who is not a member of a newer epoch",
			ch.name, e.CID, e.Epoch, author)
		return nil
	}
	switch b.Kind {
	case model.KindText, model.KindAction:
		b.File, b.Rekey = nil, nil
	case model.KindFile:
		if b.File == nil || b.File.CID == "" {
			return nil
		}
		if _, err := cid.Decode(b.File.CID); err != nil {
			return nil
		}
		b.Rekey = nil
	case model.KindRekey:
		return ch.handleRekey(e, b)
	case model.KindTopic:
		if !validTopic(b.Text) {
			return nil
		}
		b.File, b.Rekey = nil, nil
	default:
		return nil
	}
	if err := ch.c.st.AddEpochMembers(ch.keys.Topic, e.Epoch, author); err != nil {
		ch.c.logf("chat: %s: epoch members: %v", ch.name, err)
	}
	ch.store(e, b)
	if b.Kind == model.KindTopic {
		ch.noteTopic(ch.message(e, b))
	}
	return nil
}

// message builds the cached message of entry e with body b.
func (ch *channel) message(e *mlog.Entry, b model.Body) model.Message {
	c := ch.c
	author := e.Author.String()
	msg := model.Message{
		ID:     e.CID.String(),
		Buffer: ch.name,
		Author: author,
		Nick:   cleanNick(b.Nick),
		Kind:   b.Kind,
		Text:   b.Text,
		File:   b.File,
		TS:     b.TS,
		Clock:  e.Clock,
		Mine:   author == c.selfStr,
	}
	if b.Kind == model.KindRekey {
		msg.Text, msg.File = ch.rekeyText(author, b.Rekey), nil
	}
	if msg.TS.IsZero() {
		msg.TS = time.Now().UTC()
	}
	return msg
}

// store caches a received entry's message and emits it if it is new.
func (ch *channel) store(e *mlog.Entry, b model.Body) {
	c := ch.c
	msg := ch.message(e, b)
	inserted, err := c.st.AddMessage(msg)
	if err != nil {
		c.logf("chat: %s: store message: %v", ch.name, err)
		return
	}
	c.seen(msg.Author, msg.Nick, b.Age, msg.TS)
	if !inserted || ch.ctx.Err() != nil {
		return
	}
	m := msg
	c.emit(Event{Type: EvMessage, Buffer: ch.name, Msg: &m})
	if msg.Kind == model.KindFile && !msg.Mine {
		c.autoFetch(ch, *msg.File)
	}
}

// send seals body with the current key epoch, appends it to the log,
// caches and emits it, then broadcasts the entry.
func (ch *channel) send(ctx context.Context, body model.Body) error {
	if lo := ch.lockedOut(); lo != 0 {
		return ch.errLockedOut(lo)
	}
	_, err := ch.sendWith(ctx, body, ch.current(), nil)
	return err
}

// sendWith is send with an explicit key. appended, if not nil, runs right
// after the entry is in the log. It returns the entry (nil if it was not
// appended) and an error if anything failed (the entry may still have
// been appended).
func (ch *channel) sendWith(ctx context.Context, body model.Body, k epochKey, appended func(*mlog.Entry)) (*mlog.Entry, error) {
	c := ch.c
	pt, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	sealed, err := crypto.Seal(k.msg, pt, sealAD(ch.keys.Topic, k.epoch))
	if err != nil {
		return nil, err
	}
	e, raw, err := ch.log.AppendDraft(ctx, mlog.Draft{Body: sealed, Epoch: k.epoch})
	if err != nil {
		return nil, fmt.Errorf("append to %s: %w", ch.name, err)
	}
	if appended != nil {
		appended(e)
	}
	if body.Kind != model.KindRekey {
		if err := c.st.AddEpochMembers(ch.keys.Topic, k.epoch, c.selfStr); err != nil {
			c.logf("chat: %s: epoch members: %v", ch.name, err)
		}
	}
	msg := ch.message(e, body)
	if inserted, err := c.st.AddMessage(msg); err != nil {
		c.logf("chat: %s: store own message: %v", ch.name, err)
	} else if inserted {
		c.emit(Event{Type: EvMessage, Buffer: ch.name, Msg: &msg})
	}
	pctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	if err := ch.publish(pctx, envelope{T: envEntry, B: raw, P: e.Body}); err != nil {
		// The entry is in the log; peers will still get it via heads.
		return e, fmt.Errorf("message saved but broadcast failed: %w", err)
	}
	return e, nil
}

// --- peers ---

func (c *Client) kickPeers() {
	select {
	case c.peersKick <- struct{}{}:
	default:
	}
}

func (c *Client) peersLoop() {
	t := time.NewTicker(c.opts.PeersInterval)
	defer t.Stop()
	last := map[string]int{}
	for {
		c.emitPeers(last)
		select {
		case <-c.ctx.Done():
			return
		case <-t.C:
		case <-c.peersKick:
		}
	}
}

// emitPeers emits EvPeers for every count that changed since last.
func (c *Client) emitPeers(last map[string]int) {
	cur := map[string]int{"": len(c.n.ConnectedPeers())}
	for _, ch := range c.sortedChannels() {
		cur[ch.name] = len(ch.topic.Peers())
	}
	for name := range last {
		if _, ok := cur[name]; !ok {
			delete(last, name)
		}
	}
	names := make([]string, 0, len(cur))
	for name := range cur {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		n := cur[name]
		if old, ok := last[name]; ok && old == n {
			continue
		}
		last[name] = n
		c.emit(Event{Type: EvPeers, Buffer: name, Count: n})
	}
}
