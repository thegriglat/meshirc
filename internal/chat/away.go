package chat

// Away (/away, /back).
//
// The own state lives in memory only (like IRC, it does not survive a
// restart). Who learns it, and how:
//
//   - DM partners: every DM carries model.Body.Away; while away, the first
//     DM from each peer is answered once with a KindAway DM ("greg is away:
//     text"). The state rides on the DM stream, which is end-to-end
//     encrypted, so only that peer sees it.
//   - Channel members: an "away" topic envelope outside the log (nothing is
//     written to the history, which is kept forever):
//     {"t":"away","e":<epoch>,"s":<sealed>} where s is
//     {"away":"text","ts":…} sealed with the channel's current epoch key and
//     the AD topic/epoch/away/<author peer ID>. Only holders of the current
//     key read it (not, say, members excluded by /rekey, who still know the
//     topic), and gossipsub signing authenticates the sender. It is
//     published when the state changes and, while away, with every heads
//     announce (so peers that join later learn it); receivers forget it
//     after awayChannelTTL without a refresh. "Back" is one envelope with
//     an empty text.

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/thegriglat/meshirc/internal/crypto"
	"github.com/thegriglat/meshirc/internal/model"
	"github.com/thegriglat/meshirc/internal/node"
)

// MaxAwayLen is the maximum length of an away message in bytes.
const MaxAwayLen = 300

// envAway is the topic envelope type of an away announcement.
const envAway = "away"

const (
	// awayDMTTL: how long an away state learned from a DM is believed
	// without news (DM partners get no periodic refresh).
	awayDMTTL = time.Hour
	// awayReplyTimeout bounds sending the automatic reply.
	awayReplyTimeout = 30 * time.Second
)

// awayChannelTTL is how long an away state learned in a channel lasts
// without a refresh: a few heads intervals.
func (c *Client) awayChannelTTL() time.Duration {
	return max(3*c.opts.HeadsInterval, 3*time.Minute)
}

// awayState is the own and the peers' away state (Client.away).
type awayState struct {
	text    string
	replied map[string]bool // peers auto-replied to in this away period
	peers   map[string]peerAway
}

type peerAway struct {
	text  string
	ts    time.Time // author's clock: older news is ignored
	until time.Time // forgotten after this
}

// awayEnvelope is the "away" topic message.
type awayEnvelope struct {
	T string `json:"t"`
	E uint64 `json:"e,omitempty"`
	S []byte `json:"s"`
}

// awayPayload is the sealed content of an awayEnvelope.
type awayPayload struct {
	Away string    `json:"away,omitempty"`
	TS   time.Time `json:"ts"`
}

func awayAD(topic string, epoch uint64, author string) []byte {
	return []byte(topic + "/epoch/" + strconv.FormatUint(epoch, 10) + "/away/" + author)
}

// cleanAway makes an away text safe: valid UTF-8, no control characters,
// single-spaced, at most MaxAwayLen bytes.
func cleanAway(s string) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	for len(s) > MaxAwayLen {
		_, n := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-n]
	}
	return s
}

// Away implements Backend.
func (c *Client) Away() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.away.text
}

// SetAway implements Backend.
func (c *Client) SetAway(ctx context.Context, text string) error {
	if len(text) > MaxAwayLen {
		return fmt.Errorf("away message too long (%d > %d bytes)", len(text), MaxAwayLen)
	}
	text = cleanAway(text)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return ErrClosed
	}
	was := c.away.text
	c.away.text = text
	c.away.replied = map[string]bool{}
	c.mu.Unlock()
	if text == "" && was == "" {
		return nil
	}
	for _, ch := range c.sortedChannels() {
		ch.publishAway(ctx, text)
	}
	c.emit(Event{Type: EvAway, Text: c.selfStr})
	return nil
}

// PeerAway implements Backend.
func (c *Client) PeerAway(peerID string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if peerID == c.selfStr {
		return c.away.text, c.away.text != ""
	}
	a, ok := c.away.peers[peerID]
	if !ok || a.text == "" || time.Now().After(a.until) {
		return "", false
	}
	return a.text, true
}

// setPeerAway records the away state of a peer learned in buffer (author's
// timestamp ts) and emits EvAway when it changed.
func (c *Client) setPeerAway(peerID, text string, ts time.Time, ttl time.Duration, buffer string) {
	if peerID == c.selfStr {
		return
	}
	text = cleanAway(text)
	now := time.Now()
	c.mu.Lock()
	if c.away.peers == nil {
		c.away.peers = map[string]peerAway{}
	}
	old, had := c.away.peers[peerID]
	if had && ts.Before(old.ts) {
		c.mu.Unlock()
		return // older news (replay, reordering)
	}
	oldText := ""
	if had && now.Before(old.until) {
		oldText = old.text
	}
	if text == "" {
		// keep the timestamp so that an older "away" cannot come back
		c.away.peers[peerID] = peerAway{ts: ts}
	} else {
		c.away.peers[peerID] = peerAway{text: text, ts: ts, until: now.Add(ttl)}
	}
	c.mu.Unlock()
	if text != oldText {
		c.emit(Event{Type: EvAway, Buffer: buffer, Text: peerID})
	}
}

// --- DMs ---

// afterDM runs for every received DM of a message kind: it notes the
// sender's away state and, if we are away, sends the automatic reply once
// per peer and away period.
func (c *Client) afterDM(from peer.ID, b model.Body, ts time.Time) {
	fs := from.String()
	c.setPeerAway(fs, b.Away, ts, awayDMTTL, model.DMBuffer(fs))
	c.mu.Lock()
	text := c.away.text
	reply := text != "" && !c.away.replied[fs]
	if reply {
		c.away.replied[fs] = true
	}
	c.mu.Unlock()
	if !reply {
		return
	}
	c.bg.Go(func() {
		body := c.body(model.KindAway, text)
		body.Away = text
		data, err := json.Marshal(body)
		if err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(c.ctx, awayReplyTimeout)
		defer cancel()
		if err := c.n.SendDirect(ctx, from, data); err != nil {
			c.logf("chat: away reply to %s: %v", fs, err)
		}
	})
}

// handleAwayDM handles a KindAway DM: the peer's automatic away reply.
func (c *Client) handleAwayDM(from peer.ID, b model.Body) {
	fs := from.String()
	ts := b.TS
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	text := cleanAway(b.Text)
	if text == "" {
		return
	}
	c.noteAuthor(model.DMBuffer(fs), fs, cleanNick(b.Nick), b.Age, ts)
	c.setPeerAway(fs, text, ts, awayDMTTL, model.DMBuffer(fs))
	c.notice(model.DMBuffer(fs), "%s is away: %s", c.displayNick(fs), text)
}

// --- channels ---

// publishAway announces text ("" = back) on the channel topic, sealed with
// the current key epoch. Nothing is sent when locked out of the newest
// epoch.
func (ch *channel) publishAway(ctx context.Context, text string) {
	if ch.lockedOut() != 0 {
		return
	}
	k := ch.current()
	pt, err := json.Marshal(awayPayload{Away: text, TS: time.Now().UTC()})
	if err != nil {
		return
	}
	sealed, err := crypto.Seal(k.msg, pt, awayAD(ch.keys.Topic, k.epoch, ch.c.selfStr))
	if err != nil {
		return
	}
	data, err := json.Marshal(awayEnvelope{T: envAway, E: k.epoch, S: sealed})
	if err != nil {
		return
	}
	pctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	if err := ch.topic.Publish(pctx, data); err != nil && ch.ctx.Err() == nil {
		ch.c.logf("chat: %s: publish away: %v", ch.name, err)
	}
}

// refreshAway re-announces the own away state while away (called with
// every heads announce).
func (ch *channel) refreshAway() {
	if text := ch.c.Away(); text != "" {
		ch.publishAway(ch.ctx, text)
	}
}

// handleAway handles an "away" topic envelope from m.From.
func (ch *channel) handleAway(m node.TopicMsg) {
	var env awayEnvelope
	if err := json.Unmarshal(m.Data, &env); err != nil || len(env.S) == 0 {
		return
	}
	from := m.From.String()
	ad := awayAD(ch.keys.Topic, env.E, from)
	for _, k := range ch.keysFor(env.E) {
		pt, err := crypto.Open(k.msg, env.S, ad)
		if err != nil {
			continue
		}
		var p awayPayload
		if err := json.Unmarshal(pt, &p); err != nil {
			return
		}
		ttl := ch.c.awayChannelTTL()
		if p.TS.IsZero() || time.Since(p.TS) > ttl {
			return // stale (or replayed long after)
		}
		ch.c.setPeerAway(from, p.Away, p.TS, ttl, ch.name)
		return
	}
}
