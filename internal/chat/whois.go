package chat

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/thegriglat/meshirc/internal/keys"
	"github.com/thegriglat/meshirc/internal/node"
)

// EvWarning: Buffer + Text: a line the UI must make stand out (e.g. a nick
// now used by a different key). Kept apart from the iota list in api.go so
// that it never collides with event types added there.
const EvWarning EventType = 100

// PeerBackend is the part of Backend behind /whois, /ignore and /notify.
type PeerBackend interface {
	// Whois describes a peer: target is a nick, "nick·abcd" or peer ID (the
	// own ones included). A nick used by several keys gives an
	// *AmbiguousError listing them. Reads the local store, no network.
	Whois(target string) (WhoisInfo, error)

	// Ignore hides a peer (nick, nick·abcd or peer ID): its channel
	// messages are still received and stored (the log must stay whole) but
	// not emitted nor returned by History/Files; its DMs (and so its
	// invites) are dropped. Persistent. Returns the peer ID.
	Ignore(target string) (peerID string, err error)
	// Unignore undoes Ignore; History returns the peer's messages again.
	Unignore(target string) (peerID string, err error)
	// Ignored lists the ignored peer IDs in the order they were added.
	Ignored() []string

	// NotifyLevel returns the notify level of a buffer (#chan or @peerID;
	// NotifyAll if never set). Memory only.
	NotifyLevel(buffer string) NotifyLevel
	// SetNotifyLevel stores the level of a buffer: "#chan", "@peerID",
	// "@nick" or "nick". Returns the canonical buffer name.
	SetNotifyLevel(buffer string, level NotifyLevel) (string, error)
}

// WhoisInfo is what Whois knows about a peer.
type WhoisInfo struct {
	PeerID string
	Nick   string // last known nick ("" if never seen)
	Self   bool
	// Fingerprint is for checking a key face to face: 5 groups of 4 hex
	// digits of SHA-256 over the Ed25519 public key (see Fingerprint).
	Fingerprint string
	Age         string    // announced age recipient ("" if unknown)
	Conn        string    // "direct", "relay", "relay (limited)" or "not connected"; "" for self
	LastSeen    time.Time // newest message/nick sighting (zero if never)
	Channels    []string  // joined channels the peer is in or wrote to
	PastNicks   []string  // earlier nicks, most recent first
	Ignored     bool
}

// Online reports whether there is a connection to the peer now.
func (w WhoisInfo) Online() bool { return w.Self || (w.Conn != "" && w.Conn != node.ConnNone.String()) }

// AmbiguousError is returned when a nick belongs to several keys.
type AmbiguousError struct {
	Nick       string
	Candidates []string // "nick·abcd"
	IDs        []string // peer IDs, same order
}

func (e *AmbiguousError) Error() string {
	return fmt.Sprintf("nick %s is used by %d keys: %s - say which: nick·abcd or the peer ID",
		e.Nick, len(e.Candidates), strings.Join(e.Candidates, ", "))
}

// Fingerprint returns the fingerprint of a peer ID's public key:
// "3f9a 0c12 77e1 b0d4 9e2a" (80 bits, easy to read aloud).
func Fingerprint(peerID string) (string, error) {
	id, err := peer.Decode(peerID)
	if err != nil {
		return "", err
	}
	pub, err := id.ExtractPublicKey()
	if err != nil {
		return "", err
	}
	raw, err := pub.Raw()
	if err != nil {
		return "", err
	}
	return FingerprintOf(raw), nil
}

// FingerprintOf formats the fingerprint of raw key bytes.
func FingerprintOf(raw []byte) string {
	h := sha256.Sum256(append([]byte("meshirc fingerprint\x00"), raw...))
	s := hex.EncodeToString(h[:10])
	groups := make([]string, 0, 5)
	for i := 0; i < len(s); i += 4 {
		groups = append(groups, s[i:i+4])
	}
	return strings.Join(groups, " ")
}

// Whois implements PeerBackend.
func (c *Client) Whois(target string) (WhoisInfo, error) {
	id, err := c.resolveAny(target)
	if err != nil {
		return WhoisInfo{}, err
	}
	w := WhoisInfo{PeerID: id, Nick: c.NickOf(id), Self: id == c.selfStr, Ignored: c.isIgnored(id)}
	w.Fingerprint, _ = Fingerprint(id)
	if w.Self {
		w.Age = c.ageRcpt
		for _, ch := range c.sortedChannels() {
			w.Channels = append(w.Channels, ch.name)
		}
		return w, nil
	}
	if w.Age, err = c.st.PeerAge(id); err != nil {
		return w, err
	}
	pid, _ := peer.Decode(id)
	w.Conn = c.n.PeerConnState(pid).String()
	if w.LastSeen, err = c.st.LastSeen(id); err != nil {
		return w, err
	}
	wrote, err := c.st.AuthorBuffers(id)
	if err != nil {
		return w, err
	}
	for _, ch := range c.sortedChannels() {
		if slices.Contains(wrote, ch.name) || slices.Contains(ch.topic.Peers(), pid) {
			w.Channels = append(w.Channels, ch.name)
		}
	}
	hist, err := c.st.NickHistory(id)
	if err != nil {
		return w, err
	}
	for _, u := range hist {
		if !strings.EqualFold(u.Nick, w.Nick) {
			w.PastNicks = append(w.PastNicks, u.Nick)
		}
	}
	return w, nil
}

// resolveAny is resolvePeer for /whois: self allowed, earlier nicks
// considered when no peer currently has the nick, ambiguity as
// *AmbiguousError.
func (c *Client) resolveAny(target string) (string, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return "", errors.New("empty target")
	}
	if id, err := peer.Decode(target); err == nil {
		return id.String(), nil
	}
	nick, suffix := target, ""
	if i := strings.LastIndex(target, "·"); i >= 0 {
		nick, suffix = target[:i], target[i+len("·"):]
	}
	match := func(ids []string) []string {
		var out []string
		for _, id := range ids {
			if (suffix == "" || strings.HasSuffix(id, suffix)) && !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
		return out
	}
	cur, err := c.st.PeersByNick(nick)
	if err != nil {
		return "", err
	}
	if strings.EqualFold(nick, c.Nick()) {
		cur = append([]string{c.selfStr}, cur...)
	}
	cands := match(cur)
	if len(cands) == 0 {
		ever, err := c.st.PeersEverNamed(nick)
		if err != nil {
			return "", err
		}
		cands = match(ever)
	}
	switch len(cands) {
	case 0:
		return "", fmt.Errorf("unknown nick %q", target)
	case 1:
		return cands[0], nil
	}
	e := &AmbiguousError{Nick: nick, IDs: cands}
	for _, id := range cands {
		e.Candidates = append(e.Candidates, c.displayNick(id))
	}
	return "", e
}

// renameWindow: a nick change is announced only for messages this recent,
// not for renames found while syncing old history.
const renameWindow = 10 * time.Minute

// defaultNick is what peers without a chosen nick are called; many keys
// share it, so it never triggers the spoofing warning.
const defaultNick = "anon"

// noteAuthor records that author used nick (and announced age recipient
// rcpt) in a message of buffer at ts, and tells the UI about renames and
// about a nick that a different key used before.
func (c *Client) noteAuthor(buffer, author, nick, rcpt string, ts time.Time) {
	if author == c.selfStr {
		return
	}
	if nick != "" {
		note, err := c.st.NoteNick(author, nick, ts)
		if err != nil {
			c.logf("chat: note nick: %v", err)
		} else {
			if cur, err := c.st.NickOf(author); err == nil && cur != "" {
				c.mu.Lock()
				c.nicks[author] = cur
				c.mu.Unlock()
			}
			if !c.isIgnored(author) {
				c.nickNotices(buffer, author, nick, note.Prev, note.Changed, note.NewForPeer, note.Others, ts)
			}
		}
	}
	if rcpt != "" && keys.ValidRecipient(rcpt) {
		if err := c.st.SetPeerAge(author, rcpt); err != nil {
			c.logf("chat: set peer age: %v", err)
		}
	}
}

func (c *Client) nickNotices(buffer, author, nick, prev string, changed, newForPeer bool, others []string, ts time.Time) {
	short := shortID(author)
	if changed && time.Since(ts) < renameWindow {
		c.notice(buffer, "%s·%s is now known as %s", prev, short, nick)
	}
	if !newForPeer || strings.EqualFold(nick, defaultNick) {
		return
	}
	var before []string
	if strings.EqualFold(nick, c.Nick()) {
		before = append(before, c.Nick()+"·"+shortID(c.selfStr)+" (you)")
	}
	for _, o := range others {
		before = append(before, nick+"·"+shortID(o))
	}
	if len(before) == 0 {
		return
	}
	c.emit(Event{Type: EvWarning, Buffer: buffer, Text: fmt.Sprintf(
		"warning: nick %s is now used by a different key (%s·%s, before: %s) — /whois to check",
		nick, nick, short, strings.Join(before, ", "))})
}
