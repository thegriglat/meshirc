package chat

// Key epochs (see PLAN.md, "Эпохи ключей и /rekey").
//
// Epoch 0 of a channel is its secret: it also names the log (topic,
// rendezvous), which never changes. /rekey picks a fresh random secret for
// epoch N+1, seals it with age to every remaining member's recipient and
// posts the result as a KindRekey body sealed with the epoch N key, in an
// entry of epoch N. New entries are sealed with the newest epoch's key; the
// epoch number is in the entry skeleton (mlog.Entry.Epoch), so a receiver
// knows which key to use. All keys are kept (store.EpochKeys), so old
// history stays readable.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ipfs/go-cid"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/thegriglat/meshirc/internal/crypto"
	"github.com/thegriglat/meshirc/internal/keys"
	"github.com/thegriglat/meshirc/internal/mlog"
	"github.com/thegriglat/meshirc/internal/model"
	"github.com/thegriglat/meshirc/internal/store"
)

// maxRekeyMembers bounds the recipients of one rekey (and so its size).
const maxRekeyMembers = 500

// maxEpoch keeps epoch numbers far from overflow (and within SQLite).
const maxEpoch = 1 << 62

// settingLockout prefixes the store setting that records, per log, the
// newest epoch we know exists but did not get the key of.
const settingLockout = "lockout/"

// epochKey is one usable key of a key epoch.
type epochKey struct {
	epoch      uint64
	secret     string
	msg, file  [crypto.KeySize]byte
	rekeyClock uint64 // clock of the announcing entry, 0 if unknown
}

func newEpochKey(name string, k store.EpochKey) epochKey {
	ck := crypto.DeriveChannelKeys(name, k.Secret)
	return epochKey{epoch: k.Epoch, secret: k.Secret, msg: ck.MsgKey, file: ck.FileKey, rekeyClock: k.RekeyClock}
}

// sealAD is the AEAD additional data of a body sealed with an epoch key:
// the topic for epoch 0 (as before epochs existed), topic + "/epoch/N" after.
func sealAD(topic string, epoch uint64) []byte {
	if epoch == 0 {
		return []byte(topic)
	}
	return []byte(topic + "/epoch/" + strconv.FormatUint(epoch, 10))
}

// loadKeys fills the keyring: epoch 0 from the channel secret, the others
// from the store. Called once by join, before the channel goroutines start.
func (ch *channel) loadKeys() error {
	ch.epochs = map[uint64][]epochKey{
		0: {{secret: ch.secret, msg: ch.keys.MsgKey, file: ch.keys.FileKey}},
	}
	stored, err := ch.c.st.EpochKeys(ch.keys.Topic)
	if err != nil {
		return err
	}
	for _, k := range stored {
		ch.putKeyLocked(newEpochKey(ch.name, k))
	}
	if v, err := ch.c.st.Setting(settingLockout + ch.keys.Topic); err == nil && v != "" {
		ch.lockout, _ = strconv.ParseUint(v, 10, 64)
	}
	return nil
}

// putKeyLocked adds k to the keyring (keys of an epoch sorted by secret).
// Must hold ch.keyMu (or be in loadKeys).
func (ch *channel) putKeyLocked(k epochKey) bool {
	ks := ch.epochs[k.epoch]
	for i, o := range ks {
		if o.secret == k.secret {
			if o.rekeyClock == 0 && k.rekeyClock != 0 {
				ks[i].rekeyClock = k.rekeyClock
			}
			return false
		}
	}
	ks = append(ks, k)
	sort.Slice(ks, func(i, j int) bool { return ks[i].secret < ks[j].secret })
	ch.epochs[k.epoch] = ks
	ch.maxEpoch = max(ch.maxEpoch, k.epoch)
	return true
}

// current returns the key new entries are sealed with: the newest epoch,
// and of its keys (several after concurrent rekeys) the one with the
// smallest secret, so every member holding the same keys picks the same.
func (ch *channel) current() epochKey {
	ch.keyMu.Lock()
	defer ch.keyMu.Unlock()
	return ch.epochs[ch.maxEpoch][0]
}

// keysFor returns the keys of an epoch (nil if none).
func (ch *channel) keysFor(epoch uint64) []epochKey {
	ch.keyMu.Lock()
	defer ch.keyMu.Unlock()
	return append([]epochKey(nil), ch.epochs[epoch]...)
}

// fileKeys returns the file keys of an epoch.
func (ch *channel) fileKeys(epoch uint64) [][crypto.KeySize]byte {
	var out [][crypto.KeySize]byte
	for _, k := range ch.keysFor(epoch) {
		out = append(out, k.file)
	}
	return out
}

// lockedOut returns the newest epoch whose key we did not get, 0 if we hold
// the current key.
func (ch *channel) lockedOut() uint64 {
	ch.keyMu.Lock()
	defer ch.keyMu.Unlock()
	if ch.lockout > ch.maxEpoch {
		return ch.lockout
	}
	return 0
}

func (ch *channel) errLockedOut(epoch uint64) error {
	return fmt.Errorf("you did not get the new key of %s (epoch %d): others can no longer read what you send; ask a member for a new invite", ch.name, epoch)
}

// open decrypts the body of e. If the key of its epoch is not known and
// the epoch is newer than every known one (it may still arrive: a rekey not
// processed yet), the entry is remembered and processed again by learnKey.
func (ch *channel) open(e *mlog.Entry) (model.Body, bool) {
	var b model.Body
	ch.keyMu.Lock()
	ks := ch.epochs[e.Epoch]
	if len(ks) == 0 {
		if e.Epoch > ch.maxEpoch && e.Epoch <= maxEpoch {
			if err := ch.c.st.AddUndecrypted(ch.keys.Topic, e.CID.String(), e.Epoch); err != nil {
				ch.c.logf("chat: %s: remember undecrypted entry: %v", ch.name, err)
			}
		}
		ch.keyMu.Unlock()
		return b, false
	}
	ks = append([]epochKey(nil), ks...)
	ch.keyMu.Unlock()
	ad := sealAD(ch.keys.Topic, e.Epoch)
	for _, k := range ks {
		pt, err := crypto.Open(k.msg, e.Body, ad)
		if err != nil {
			continue
		}
		if err := json.Unmarshal(pt, &b); err != nil {
			return b, false
		}
		return b, true
	}
	return b, false
}

// mayWrite reports whether the author of e may still write with its epoch.
// After a rekey to epoch k announced at clock R, an entry sealed with an
// older epoch is accepted from members of k (they may not have seen the
// rekey yet) or if its clock is ≤ R (written before the rekey or
// concurrently to it); otherwise it comes from an excluded member who
// keeps the old key, and is dropped.
func (ch *channel) mayWrite(e *mlog.Entry, author string) bool {
	ch.keyMu.Lock()
	type rk struct {
		epoch, clock uint64
	}
	var checks []rk
	for k := e.Epoch + 1; k <= ch.maxEpoch && k > e.Epoch; k++ {
		var clock uint64
		for _, key := range ch.epochs[k] {
			if key.rekeyClock != 0 && (clock == 0 || key.rekeyClock < clock) {
				clock = key.rekeyClock
			}
		}
		if clock != 0 && e.Clock > clock {
			checks = append(checks, rk{k, clock})
		}
	}
	ch.keyMu.Unlock()
	for _, r := range checks {
		ok, err := ch.c.st.IsEpochMember(ch.keys.Topic, r.epoch, author)
		if err != nil {
			ch.c.logf("chat: %s: epoch member: %v", ch.name, err)
			return true
		}
		if !ok {
			return false
		}
	}
	return true
}

// learnKey stores a new epoch key, records the members known to hold it
// and returns the remembered entries of that epoch, now decryptable.
func (ch *channel) learnKey(k store.EpochKey, members []string) []*mlog.Entry {
	c := ch.c
	if len(members) > 0 {
		if err := c.st.AddEpochMembers(ch.keys.Topic, k.Epoch, members...); err != nil {
			c.logf("chat: %s: epoch members: %v", ch.name, err)
		}
	}
	ch.keyMu.Lock()
	if _, err := c.st.AddEpochKey(ch.keys.Topic, k); err != nil {
		ch.keyMu.Unlock()
		c.logf("chat: %s: store epoch key: %v", ch.name, err)
		return nil
	}
	ch.putKeyLocked(newEpochKey(ch.name, k))
	if ch.lockout != 0 && ch.maxEpoch >= ch.lockout {
		ch.lockout = 0
		_ = c.st.SetSetting(settingLockout+ch.keys.Topic, "")
	}
	cids, err := c.st.TakeUndecrypted(ch.keys.Topic, k.Epoch)
	ch.keyMu.Unlock()
	if err != nil {
		c.logf("chat: %s: undecrypted entries: %v", ch.name, err)
		return nil
	}
	var out []*mlog.Entry
	for _, s := range cids {
		id, err := cid.Decode(s)
		if err != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(ch.ctx, ingestTimeout)
		e, err := ch.log.Get(ctx, id)
		cancel()
		if err != nil {
			c.logf("chat: %s: reload %s: %v", ch.name, s, err)
			continue
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Clock < out[j].Clock })
	return out
}

// setLockout records that a rekey to epoch happened without us.
func (ch *channel) setLockout(epoch uint64) {
	ch.keyMu.Lock()
	defer ch.keyMu.Unlock()
	if epoch <= ch.maxEpoch || epoch <= ch.lockout {
		return
	}
	ch.lockout = epoch
	_ = ch.c.st.SetSetting(settingLockout+ch.keys.Topic, strconv.FormatUint(epoch, 10))
}

// handleRekey processes a received KindRekey body. It caches a line for
// the buffer and, if the new key was sealed to us, learns it.
func (ch *channel) handleRekey(e *mlog.Entry, b model.Body) []*mlog.Entry {
	c := ch.c
	r := b.Rekey
	if r == nil || r.Epoch != e.Epoch+1 || r.Epoch > maxEpoch || len(r.Keys) > maxRekeyMembers {
		return nil
	}
	author := e.Author.String()
	members := []string{author}
	for p := range r.Keys {
		if _, err := peer.Decode(p); err == nil {
			members = append(members, p)
		}
	}
	var more []*mlog.Entry
	switch sealed, ok := r.Keys[c.selfStr]; {
	case ok:
		secret, err := c.keys.OpenSecret(sealed)
		if err != nil {
			c.logf("chat: %s: open rekey from %s: %v", ch.name, author, err)
			ch.setLockout(r.Epoch)
			break
		}
		more = ch.learnKey(store.EpochKey{Epoch: r.Epoch, Secret: secret, RekeyClock: e.Clock}, members)
	case author != c.selfStr:
		if err := c.st.AddEpochMembers(ch.keys.Topic, r.Epoch, members...); err != nil {
			c.logf("chat: %s: epoch members: %v", ch.name, err)
		}
		if !ch.noteRekeyClock(r.Epoch, e.Clock) {
			ch.setLockout(r.Epoch)
		}
	}
	ch.store(e, b)
	if lo := ch.lockedOut(); lo != 0 && lo == r.Epoch && author != c.selfStr {
		c.errorf(ch.name, "%s rotated the key of %s without you: new messages there are unreadable for you, and yours for them", c.displayNick(author), ch.name)
	}
	return more
}

// noteRekeyClock: we hold keys of epoch without knowing which entry
// announced it (they came with an invite link). Record the announcing
// entry's clock (the smallest seen), which mayWrite needs. Reports whether
// we hold a key of epoch at all.
func (ch *channel) noteRekeyClock(epoch, clock uint64) bool {
	ch.keyMu.Lock()
	defer ch.keyMu.Unlock()
	ks := ch.epochs[epoch]
	for i := range ks {
		if ks[i].rekeyClock == 0 || clock < ks[i].rekeyClock {
			ks[i].rekeyClock = clock
			if _, err := ch.c.st.AddEpochKey(ch.keys.Topic, store.EpochKey{Epoch: epoch, Secret: ks[i].secret, RekeyClock: clock}); err != nil {
				ch.c.logf("chat: %s: store epoch key: %v", ch.name, err)
			}
		}
	}
	return len(ks) > 0
}

// rekeyText describes a rekey for the buffer line.
func (ch *channel) rekeyText(author string, r *model.Rekey) string {
	c := ch.c
	var b strings.Builder
	fmt.Fprintf(&b, "rotated the channel key (epoch %d)", r.Epoch)
	if len(r.Removed) > 0 {
		names := make([]string, 0, len(r.Removed))
		for _, p := range r.Removed {
			if len(names) == 20 {
				names = append(names, "…")
				break
			}
			if _, err := peer.Decode(p); err == nil {
				names = append(names, c.displayNick(p))
			}
		}
		b.WriteString(", removed: " + strings.Join(names, ", "))
	}
	if author != c.selfStr && len(ch.keysFor(r.Epoch)) == 0 {
		b.WriteString(" — you did not get the new key")
	}
	return b.String()
}

// RekeyResult reports what Rekey did.
type RekeyResult struct {
	Epoch   uint64   // the new key epoch
	Sent    []string // members that got the new key ("nick·abcd")
	Removed []string // excluded members ("nick·abcd")
	NoKey   []string // members left out because their age recipient is unknown
}

// Rekey implements Backend.
func (c *Client) Rekey(ctx context.Context, channel string, exclude []string) (RekeyResult, error) {
	var res RekeyResult
	ch := c.channel(channel)
	if ch == nil {
		return res, fmt.Errorf("not in %s", channel)
	}
	if ch.secret == "" {
		return res, errors.New("a public channel has no key to rotate")
	}
	if lo := ch.lockedOut(); lo != 0 {
		return res, ch.errLockedOut(lo)
	}
	removed := map[string]bool{}
	for _, x := range exclude {
		p, err := c.resolvePeer(x)
		if err != nil {
			return res, err
		}
		removed[p.String()] = true
	}

	cur := ch.current()
	if cur.epoch+1 > maxEpoch {
		return res, errors.New("too many key epochs")
	}
	cands := map[string]bool{}
	members, err := c.st.EpochMembers(ch.keys.Topic, cur.epoch)
	if err != nil {
		return res, err
	}
	if cur.epoch == 0 {
		// Before the first rekey anyone with the secret is a member: every
		// author seen in the channel and every peer on the topic.
		authors, err := c.st.ChannelAuthors(ch.name)
		if err != nil {
			return res, err
		}
		members = append(members, authors...)
		for _, p := range ch.topic.Peers() {
			members = append(members, p.String())
		}
	}
	for _, p := range members {
		if _, err := peer.Decode(p); err == nil && p != c.selfStr && !removed[p] {
			cands[p] = true
		}
	}
	if len(cands) > maxRekeyMembers {
		return res, fmt.Errorf("too many members (%d > %d)", len(cands), maxRekeyMembers)
	}

	secret := crypto.NewSecret()
	r := &model.Rekey{Epoch: cur.epoch + 1, Keys: map[string]string{}}
	for p := range removed {
		r.Removed = append(r.Removed, p)
		res.Removed = append(res.Removed, c.displayNick(p))
	}
	sort.Strings(r.Removed)
	newMembers := []string{c.selfStr}
	for p := range cands {
		rcpt, err := c.st.PeerAge(p)
		if err != nil {
			return res, err
		}
		if rcpt == "" {
			res.NoKey = append(res.NoKey, c.displayNick(p))
			continue
		}
		sealed, err := keys.SealSecret(rcpt, secret)
		if err != nil {
			res.NoKey = append(res.NoKey, c.displayNick(p))
			continue
		}
		r.Keys[p] = sealed
		newMembers = append(newMembers, p)
		res.Sent = append(res.Sent, c.displayNick(p))
	}
	sort.Strings(res.Sent)
	sort.Strings(res.Removed)
	sort.Strings(res.NoKey)

	b := c.body(model.KindRekey, "")
	b.Rekey = r
	e, err := ch.sendWith(ctx, b, cur, func(e *mlog.Entry) {
		// Learn the new key right after the entry is appended (sealed with
		// the old one), before anything else is sent.
		ch.learnKey(store.EpochKey{Epoch: r.Epoch, Secret: secret, RekeyClock: e.Clock}, newMembers)
	})
	if e == nil {
		return res, err
	}
	res.Epoch = r.Epoch
	return res, err
}

// --- tombstones ---

// Delete implements Backend: retracts an own channel message (tombstone).
func (c *Client) Delete(ctx context.Context, buffer, id string) error {
	ch := c.channel(buffer)
	if ch == nil {
		return errors.New("only channel messages can be deleted")
	}
	m, err := c.st.Message(id)
	if errors.Is(err, store.ErrNotFound) || (err == nil && (m.Buffer != ch.name || m.Kind == model.KindDeleted)) {
		return fmt.Errorf("no such message in %s", ch.name)
	}
	if err != nil {
		return err
	}
	if m.Author != c.selfStr {
		return errors.New("you can only delete your own messages")
	}
	switch m.Kind {
	case model.KindText, model.KindAction, model.KindFile, model.KindBlock:
	default:
		// A rekey carries keys others still need.
		return fmt.Errorf("messages of kind %q cannot be deleted", m.Kind)
	}
	target, err := cid.Decode(id)
	if err != nil {
		return fmt.Errorf("bad message id: %w", err)
	}
	_, raw, err := ch.log.AppendDraft(ctx, mlog.Draft{Epoch: ch.current().epoch, Drop: []cid.Cid{target}})
	if err != nil {
		return fmt.Errorf("delete in %s: %w", ch.name, err)
	}
	ch.applyTombstone(id, c.selfStr)
	pctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	if err := ch.publish(pctx, envelope{T: envEntry, B: raw}); err != nil {
		return fmt.Errorf("deleted locally but broadcast failed: %w", err)
	}
	return nil
}

// applyTombstone hides message id if author wrote it (others' tombstones
// have no effect), deletes the blocks of its file and tells the UI.
func (ch *channel) applyTombstone(id, author string) {
	c := ch.c
	old, ok, err := c.st.HideMessage(id, author)
	if err != nil {
		c.logf("chat: %s: hide %s: %v", ch.name, id, err)
		return
	}
	if !ok {
		return
	}
	if old.File != nil {
		c.dropFile(old.File.CID)
	}
	if old.Kind == model.KindTopic {
		ch.topicRetracted()
	}
	ph := old
	ph.Kind, ph.Text, ph.File = model.KindDeleted, "", nil
	c.emit(Event{Type: EvDeleted, Buffer: ch.name, Msg: &ph})
}

// dropFile deletes the local blocks of a retracted file, now and once more
// when an auto-fetch of it in flight ends.
func (c *Client) dropFile(cidStr string) {
	root, err := cid.Decode(cidStr)
	if err != nil {
		return
	}
	c.fetchMu.Lock()
	if c.droppedFiles == nil {
		c.droppedFiles = map[string]bool{}
	}
	c.droppedFiles[cidStr] = true
	c.fetchMu.Unlock()
	ctx, cancel := context.WithTimeout(c.ctx, time.Minute)
	defer cancel()
	if _, err := c.n.DeleteFile(ctx, root); err != nil {
		c.logf("chat: delete file %s: %v", cidStr, err)
	}
}

// fileDropped reports whether a file was retracted this session.
func (c *Client) fileDropped(cidStr string) bool {
	c.fetchMu.Lock()
	defer c.fetchMu.Unlock()
	return c.droppedFiles[cidStr]
}
