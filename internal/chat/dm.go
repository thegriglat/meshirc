package chat

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/thegriglat/meshirc/internal/invite"
	"github.com/thegriglat/meshirc/internal/keys"
	"github.com/thegriglat/meshirc/internal/model"
	"github.com/thegriglat/meshirc/internal/node"
)

// validText checks a message text before sending.
func validText(text string) error {
	if strings.TrimSpace(text) == "" {
		return errors.New("empty message")
	}
	if len(text) > MaxTextLen {
		return fmt.Errorf("message too long (%d > %d bytes)", len(text), MaxTextLen)
	}
	if !utf8.ValidString(text) {
		return errors.New("message is not valid UTF-8")
	}
	return nil
}

func (c *Client) body(kind, text string) model.Body {
	return model.Body{Kind: kind, Nick: c.Nick(), Text: text, TS: time.Now().UTC(), Age: c.ageRcpt}
}

// Send implements Backend.
func (c *Client) Send(ctx context.Context, buffer, kind, text string) error {
	if kind == "" {
		kind = model.KindText
	}
	switch kind {
	case model.KindText, model.KindAction:
	case model.KindBlock:
		var err error
		if text, err = prepareBlock(text); err != nil {
			return err
		}
	default:
		return fmt.Errorf("cannot send messages of kind %q", kind)
	}
	if err := validText(text); err != nil {
		return err
	}
	if c.isClosed() {
		return ErrClosed
	}
	switch {
	case strings.HasPrefix(buffer, "#"):
		ch := c.channel(buffer)
		if ch == nil {
			return fmt.Errorf("not in %s", buffer)
		}
		return ch.send(ctx, c.body(kind, text))
	case strings.HasPrefix(buffer, "@"):
		p, err := peer.Decode(buffer[1:])
		if err != nil {
			return fmt.Errorf("bad DM buffer %q", buffer)
		}
		return c.sendDM(ctx, p, kind, text)
	}
	return errors.New("not a channel or DM buffer")
}

// Msg implements Backend.
func (c *Client) Msg(ctx context.Context, target, text string) (string, error) {
	if err := validText(text); err != nil {
		return "", err
	}
	p, err := c.resolvePeer(target)
	if err != nil {
		return "", err
	}
	if err := c.sendDM(ctx, p, model.KindText, text); err != nil {
		return "", err
	}
	return model.DMBuffer(p.String()), nil
}

// sendDM delivers a direct message and, once delivered, caches and emits it.
func (c *Client) sendDM(ctx context.Context, p peer.ID, kind, text string) error {
	if p == c.self {
		return errors.New("cannot message yourself")
	}
	if c.isClosed() {
		return ErrClosed
	}
	b := c.body(kind, text)
	b.Away = c.Away()
	data, err := json.Marshal(b)
	if err != nil {
		return err
	}
	if len(data) > node.MaxDirectSize {
		return errors.New("message too long")
	}
	wasOnline := c.n.Online(p)
	if err := c.n.SendDirect(ctx, p, data); err != nil {
		who := c.displayNick(p.String())
		if !wasOnline && !c.n.Online(p) {
			c.logf("chat: dm to %s: %v", who, err)
			return fmt.Errorf("%s is offline: direct messages are not stored, "+
				"they reach the other side only while both of you are online; try again later", who)
		}
		return fmt.Errorf("send to %s: %w", who, err)
	}
	ps := p.String()
	msg := model.Message{
		ID: randomID(), Buffer: model.DMBuffer(ps), Author: c.selfStr, Nick: b.Nick,
		Kind: kind, Text: text, TS: b.TS, Mine: true,
	}
	if _, err := c.st.AddMessage(msg); err != nil {
		c.logf("chat: store dm: %v", err)
	}
	c.openDM(ps)
	c.emit(Event{Type: EvMessage, Buffer: msg.Buffer, Msg: &msg})
	return nil
}

// openDM emits EvDMOpened the first time a DM buffer is used this session.
func (c *Client) openDM(peerID string) {
	buf := model.DMBuffer(peerID)
	c.mu.Lock()
	first := !c.dmOpened[buf]
	c.dmOpened[buf] = true
	nick := c.nicks[peerID]
	c.mu.Unlock()
	if first {
		c.emit(Event{Type: EvDMOpened, Buffer: buf, Text: nick})
	}
}

func (c *Client) dmLoop() {
	in := c.n.Direct()
	for {
		select {
		case <-c.ctx.Done():
			return
		case m, ok := <-in:
			if !ok {
				return
			}
			c.handleDM(m)
		}
	}
}

func (c *Client) handleDM(m node.DirectMsg) {
	var b model.Body
	if err := json.Unmarshal(m.Data, &b); err != nil {
		c.logf("chat: bad dm from %s: %v", m.From, err)
		return
	}
	switch b.Kind {
	case model.KindText, model.KindAction, model.KindInvite, model.KindBlock:
	case model.KindAway:
		c.handleAwayDM(m.From, b)
		return
	default:
		c.logf("chat: dm of kind %q from %s ignored", b.Kind, m.From)
		return
	}
	if len(b.Text) > MaxTextLen || !utf8.ValidString(b.Text) {
		return
	}
	if b.Kind == model.KindBlock {
		if b.Text = receivedBlock(b.Text); b.Text == "" {
			return
		}
	}
	from := m.From.String()
	if c.isIgnored(from) {
		return // DMs (and so invites) of ignored peers are dropped
	}
	ts := b.TS
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	nick := cleanNick(b.Nick)
	c.noteAuthor(model.DMBuffer(from), from, nick, b.Age, ts)
	msg := model.Message{
		ID: randomID(), Buffer: model.DMBuffer(from), Author: from, Nick: nick,
		Kind: b.Kind, Text: b.Text, TS: ts,
	}
	if _, err := c.st.AddMessage(msg); err != nil {
		c.logf("chat: store dm: %v", err)
	}
	c.openDM(from)
	c.emit(Event{Type: EvMessage, Buffer: msg.Buffer, Msg: &msg})
	c.afterDM(m.From, b, ts)
}

// Invite implements Backend (see the Backend doc for the target forms).
func (c *Client) Invite(ctx context.Context, target, channel string) (string, error) {
	ch := c.channel(channel)
	if ch == nil {
		return "", fmt.Errorf("not in %s", channel)
	}
	target = strings.TrimSpace(target)
	plain := ch.plainInvite()
	sealed := func(rcpt string) (string, error) {
		if ch.secret == "" {
			return plain.String(), nil // public channel: nothing to hide
		}
		s, err := keys.SealSecret(rcpt, ch.joinSecret())
		if err != nil {
			return "", err
		}
		return invite.Invite{Channel: ch.name, Sealed: s, Inviter: c.selfStr}.String(), nil
	}

	switch {
	case strings.HasPrefix(target, "age1"):
		if !keys.ValidRecipient(target) {
			return "", fmt.Errorf("invalid age recipient %q", target)
		}
		return sealed(target)
	case strings.HasPrefix(target, keys.IDCardPrefix):
		return "", c.inviteCard(ctx, target, sealed)
	}

	p, err := c.resolvePeer(target)
	if err != nil {
		return "", err
	}
	link := plain.String()
	if ch.secret != "" {
		rcpt, err := c.st.PeerAge(p.String())
		if err != nil {
			return "", err
		}
		if rcpt != "" {
			if link, err = sealed(rcpt); err != nil {
				return "", err
			}
		}
	}
	if err := c.sendDM(ctx, p, model.KindInvite, link); err != nil {
		return "", err
	}
	return "", nil
}

// inviteCard delivers an invite addressed to the age key of an ID card by
// DM to the card's peer, which must be online: the invite goes only to
// someone reachable right now, never through another messenger. The
// card's age key is used for this invite only (a card is not a signed
// statement of its peer, so it does not replace the key the peer announces).
func (c *Client) inviteCard(ctx context.Context, card string, sealed func(rcpt string) (string, error)) error {
	pid, rcpt, err := keys.ParseIDCard(card)
	if err != nil {
		return err
	}
	p, err := peer.Decode(pid)
	if err != nil {
		return err
	}
	if p == c.self {
		return errors.New("that is your own ID card")
	}
	link, err := sealed(rcpt)
	if err != nil {
		return err
	}
	if c.isClosed() {
		return ErrClosed
	}
	if err := c.n.Reach(ctx, p); err != nil {
		c.logf("chat: invite %s: %v", p, err)
		return fmt.Errorf("%s is not reachable now: an invite goes only to someone online; "+
			"ask them to start meshirc and try again", c.displayNick(pid))
	}
	return c.sendDM(ctx, p, model.KindInvite, link)
}

func randomID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("chat: rand: " + err.Error())
	}
	return "dm-" + hex.EncodeToString(b[:])
}
