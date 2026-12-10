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
// {"t":"entry","b":"<base64 raw entry block>"} or {"t":"heads","h":[cids]}.
type envelope struct {
	T string   `json:"t"`
	B []byte   `json:"b,omitempty"`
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
func (c *Client) Join(ctx context.Context, channel, secret string) error {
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

// InviteLink implements Backend: a plain (k=) link with the own peer ID.
func (c *Client) InviteLink(channel string) (string, error) {
	ch := c.channel(channel)
	if ch == nil {
		return "", fmt.Errorf("not in %s", channel)
	}
	return invite.Invite{Channel: ch.name, Secret: ch.secret, Inviter: c.selfStr}.String(), nil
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
	secret := inv.Secret
	if inv.Sealed != "" {
		secret, err = c.keys.OpenSecret(inv.Sealed)
		if err != nil {
			return errors.New("this invite is addressed to someone else")
		}
	}
	if err := c.Join(ctx, inv.Channel, secret); err != nil {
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
		ch.ingest(env.B)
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
func (ch *channel) ingest(raw []byte) {
	if len(raw) == 0 || len(raw) > mlog.MaxEntrySize {
		return
	}
	if _, err := mlog.Decode(raw); err != nil {
		return // not a valid entry: do not even store it
	}
	ctx, cancel := context.WithTimeout(ch.ctx, ingestTimeout)
	defer cancel()
	c, err := ch.c.n.Blocks().Put(ctx, raw)
	if err != nil {
		ch.c.logf("chat: %s: put entry: %v", ch.name, err)
		return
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

// process decrypts new log entries, caches them and emits EvMessage for
// the ones not seen before. Entries that do not decrypt are skipped.
func (ch *channel) process(entries []*mlog.Entry) {
	c := ch.c
	for _, e := range entries {
		pt, err := crypto.Open(ch.keys.MsgKey, e.Body, []byte(ch.keys.Topic))
		if err != nil {
			continue
		}
		var b model.Body
		if err := json.Unmarshal(pt, &b); err != nil {
			continue
		}
		switch b.Kind {
		case model.KindText, model.KindAction:
			b.File = nil
		case model.KindFile:
			if b.File == nil || b.File.CID == "" {
				continue
			}
			if _, err := cid.Decode(b.File.CID); err != nil {
				continue
			}
		default:
			continue
		}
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
		if msg.TS.IsZero() {
			msg.TS = time.Now().UTC()
		}
		inserted, err := c.st.AddMessage(msg)
		if err != nil {
			c.logf("chat: %s: store message: %v", ch.name, err)
			continue
		}
		c.seen(author, msg.Nick, b.Age, msg.TS)
		if !inserted || ch.ctx.Err() != nil {
			continue
		}
		m := msg
		c.emit(Event{Type: EvMessage, Buffer: ch.name, Msg: &m})
		if msg.Kind == model.KindFile && !msg.Mine {
			c.autoFetch(ch, *msg.File)
		}
	}
}

// send seals body, appends it to the log, caches and emits it, then
// broadcasts the entry.
func (ch *channel) send(ctx context.Context, body model.Body) error {
	c := ch.c
	pt, err := json.Marshal(body)
	if err != nil {
		return err
	}
	sealed, err := crypto.Seal(ch.keys.MsgKey, pt, []byte(ch.keys.Topic))
	if err != nil {
		return err
	}
	e, raw, err := ch.log.Append(ctx, sealed)
	if err != nil {
		return fmt.Errorf("append to %s: %w", ch.name, err)
	}
	msg := model.Message{
		ID: e.CID.String(), Buffer: ch.name, Author: c.selfStr, Nick: body.Nick,
		Kind: body.Kind, Text: body.Text, File: body.File, TS: body.TS, Clock: e.Clock, Mine: true,
	}
	if inserted, err := c.st.AddMessage(msg); err != nil {
		c.logf("chat: %s: store own message: %v", ch.name, err)
	} else if inserted {
		c.emit(Event{Type: EvMessage, Buffer: ch.name, Msg: &msg})
	}
	pctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	if err := ch.publish(pctx, envelope{T: envEntry, B: raw}); err != nil {
		// The entry is in the log; peers will still get it via heads.
		return fmt.Errorf("message saved but broadcast failed: %w", err)
	}
	return nil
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
