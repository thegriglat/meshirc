// Package invite encodes and parses meshirc:// invite links.
//
// Format: meshirc://join/<channel without '#', path-escaped>?k=<secret>&p=<peerID>
// k is omitted for public channels; p (inviter peer ID, a discovery hint) is
// optional. Addressed invites carry e=<sealed secret> instead of k (see
// Invite.Sealed); a link with both k and e is rejected.
//
// Key epochs: once a channel was rekeyed, a k= link also carries the current
// epoch number and its secret, n=<epoch>&x=<epoch secret>. k stays the
// channel secret (it names the log: topic and rendezvous are derived from
// it). In an e= link the epoch travels inside the sealed value, see
// JoinSecret.
package invite

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/libp2p/go-libp2p/core/peer"
)

// Scheme is the URL scheme of invite links.
const Scheme = "meshirc"

// MaxChannelLen is the maximum channel name length in bytes, including the
// leading '#'.
const MaxChannelLen = 64

// Invite is a parsed invite link.
type Invite struct {
	Channel string // with leading '#'
	Secret  string // "" for public channels
	Inviter string // peer ID string, may be ""
	// Sealed is the channel secret encrypted with age to one recipient
	// (base64url, no padding, query param "e"). Mutually exclusive with
	// Secret. Open it with keys.Identity.OpenSecret, then ParseJoinSecret.
	Sealed string
	// Epoch and EpochKey are the current key epoch (≥ 1, query param "n")
	// and its secret ("x") of a rekeyed channel; 0 and "" before any rekey.
	// Only together with Secret.
	Epoch    uint64
	EpochKey string
}

// JoinSecret packs what an addressed (sealed) invite carries: the channel
// secret alone, or after a rekey "secret\nepoch\nepochKey".
func JoinSecret(secret string, epoch uint64, epochKey string) string {
	if epoch == 0 || epochKey == "" {
		return secret
	}
	return secret + "\n" + strconv.FormatUint(epoch, 10) + "\n" + epochKey
}

// ParseJoinSecret reverses JoinSecret.
func ParseJoinSecret(s string) (secret string, epoch uint64, epochKey string, err error) {
	parts := strings.Split(s, "\n")
	switch len(parts) {
	case 1:
		return s, 0, "", nil
	case 3:
		epoch, err := strconv.ParseUint(parts[1], 10, 64)
		if err != nil || epoch == 0 || parts[0] == "" || parts[2] == "" {
			return "", 0, "", errors.New("invite: bad sealed secret")
		}
		return parts[0], epoch, parts[2], nil
	}
	return "", 0, "", errors.New("invite: bad sealed secret")
}

// String renders the invite link. A leading '#' on Channel is optional.
func (i Invite) String() string {
	u := url.URL{
		Scheme: Scheme,
		Host:   "join",
		Path:   "/" + strings.TrimPrefix(i.Channel, "#"),
	}
	q := url.Values{}
	if i.Secret != "" {
		q.Set("k", i.Secret)
	}
	if i.Sealed != "" {
		q.Set("e", i.Sealed)
	}
	if i.Epoch > 0 && i.EpochKey != "" {
		q.Set("n", strconv.FormatUint(i.Epoch, 10))
		q.Set("x", i.EpochKey)
	}
	if i.Inviter != "" {
		q.Set("p", i.Inviter)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// Parse parses an invite link. It validates the scheme, host ("join"),
// channel name (non-empty, no spaces/commas/control chars, at most 64 bytes
// including the leading '#') and, if present, that p is a valid libp2p peer ID.
func Parse(s string) (Invite, error) {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil {
		return Invite{}, fmt.Errorf("invite: %w", err)
	}
	if u.Scheme != Scheme {
		return Invite{}, fmt.Errorf("invite: scheme %q, want %q", u.Scheme, Scheme)
	}
	if u.Opaque != "" || u.Host != "join" || u.User != nil {
		return Invite{}, errors.New(`invite: host must be "join"`)
	}
	raw := strings.TrimPrefix(u.EscapedPath(), "/")
	name, err := url.PathUnescape(raw)
	if err != nil {
		return Invite{}, fmt.Errorf("invite: bad channel: %w", err)
	}
	ch := "#" + name // the path is the channel without its leading '#'
	if err := validChannel(ch); err != nil {
		return Invite{}, err
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return Invite{}, fmt.Errorf("invite: bad query: %w", err)
	}
	inv := Invite{Channel: ch, Secret: q.Get("k"), Inviter: q.Get("p"), Sealed: q.Get("e")}
	if inv.Secret != "" && inv.Sealed != "" {
		return Invite{}, errors.New("invite: link has both k and e")
	}
	if n, x := q.Get("n"), q.Get("x"); n != "" || x != "" {
		epoch, err := strconv.ParseUint(n, 10, 64)
		if err != nil || epoch == 0 || x == "" || inv.Secret == "" {
			return Invite{}, errors.New("invite: bad key epoch (n and x go together, with k)")
		}
		inv.Epoch, inv.EpochKey = epoch, x
	}
	if inv.Inviter != "" {
		if _, err := peer.Decode(inv.Inviter); err != nil {
			return Invite{}, fmt.Errorf("invite: bad inviter peer ID: %w", err)
		}
	}
	return inv, nil
}

// ValidChannel checks a channel name (with leading '#') by the same rules
// Parse applies.
func ValidChannel(ch string) error {
	if !strings.HasPrefix(ch, "#") {
		return errors.New("invite: channel name must start with '#'")
	}
	return validChannel(ch)
}

func validChannel(ch string) error {
	if len(ch) <= 1 {
		return errors.New("invite: empty channel name")
	}
	if len(ch) > MaxChannelLen {
		return fmt.Errorf("invite: channel name longer than %d bytes", MaxChannelLen)
	}
	if !utf8.ValidString(ch) {
		return errors.New("invite: channel name is not valid UTF-8")
	}
	for _, r := range ch[1:] {
		if r == ',' || unicode.IsSpace(r) || unicode.IsControl(r) {
			return fmt.Errorf("invite: invalid character %q in channel name", r)
		}
	}
	return nil
}
