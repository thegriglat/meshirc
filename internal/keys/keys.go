// Package keys manages the node's age identity and distributes channel
// secrets sealed to other peers' age recipients (see PLAN.md, "Раздача
// ключа канала через age").
package keys

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"filippo.io/age"
	"github.com/libp2p/go-libp2p/core/peer"
)

// IDCardPrefix is the prefix of ID cards.
const IDCardPrefix = "meshirc://id/"

// maxSecretLen bounds what OpenSecret accepts (channel secrets are short).
const maxSecretLen = 4 << 10

// Identity is the local age X25519 identity, separate from the libp2p key.
type Identity struct {
	id *age.X25519Identity
}

// LoadOrCreate loads the identity from path (an "AGE-SECRET-KEY-1…" line,
// file mode 0600) or generates and stores a new one (atomic write).
func LoadOrCreate(path string) (*Identity, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		id, err := parseKeyFile(data)
		if err != nil {
			return nil, fmt.Errorf("keys: %s: %w", path, err)
		}
		return &Identity{id: id}, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("keys: %w", err)
	}
	id, err := age.GenerateX25519Identity()
	if err != nil {
		return nil, fmt.Errorf("keys: generate: %w", err)
	}
	if err := writeAtomic(path, []byte(id.String()+"\n")); err != nil {
		return nil, fmt.Errorf("keys: %w", err)
	}
	return &Identity{id: id}, nil
}

func parseKeyFile(data []byte) (*age.X25519Identity, error) {
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		return age.ParseX25519Identity(line)
	}
	return nil, errors.New("no age identity found")
}

func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".age.key-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // no-op after a successful rename
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Recipient returns the public recipient string ("age1…").
func (i *Identity) Recipient() string { return i.id.Recipient().String() }

// OpenSecret decrypts a value produced by SealSecret for this identity.
func (i *Identity) OpenSecret(sealed string) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(sealed)
	if err != nil {
		return "", fmt.Errorf("keys: sealed secret: %w", err)
	}
	r, err := age.Decrypt(bytes.NewReader(raw), i.id)
	if err != nil {
		return "", fmt.Errorf("keys: open secret: %w", err)
	}
	pt, err := io.ReadAll(io.LimitReader(r, maxSecretLen+1))
	if err != nil {
		return "", fmt.Errorf("keys: open secret: %w", err)
	}
	if len(pt) > maxSecretLen {
		return "", errors.New("keys: sealed secret too large")
	}
	return string(pt), nil
}

// SealSecret encrypts secret with age to recipient ("age1…") and returns
// base64url without padding (compact enough for a link). Use armor-free
// binary age output.
func SealSecret(recipient, secret string) (string, error) {
	rcp, err := age.ParseX25519Recipient(recipient)
	if err != nil {
		return "", fmt.Errorf("keys: bad recipient: %w", err)
	}
	var buf bytes.Buffer
	w, err := age.Encrypt(&buf, rcp)
	if err != nil {
		return "", fmt.Errorf("keys: seal: %w", err)
	}
	if _, err := io.WriteString(w, secret); err != nil {
		return "", fmt.Errorf("keys: seal: %w", err)
	}
	if err := w.Close(); err != nil {
		return "", fmt.Errorf("keys: seal: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf.Bytes()), nil
}

// ValidRecipient reports whether s parses as an age X25519 recipient.
func ValidRecipient(s string) bool {
	_, err := age.ParseX25519Recipient(s)
	return err == nil
}

// IDCard renders meshirc://id/<peerID>?age=<recipient>.
func IDCard(peerID, recipient string) string {
	return IDCardPrefix + peerID + "?age=" + url.QueryEscape(recipient)
}

// ParseIDCard parses an ID card, validating the peer ID and recipient.
func ParseIDCard(s string) (peerID, recipient string, err error) {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil {
		return "", "", fmt.Errorf("keys: id card: %w", err)
	}
	if u.Scheme != "meshirc" || u.Host != "id" || u.Opaque != "" || u.User != nil {
		return "", "", errors.New("keys: not a meshirc://id/ card")
	}
	peerID = strings.TrimPrefix(u.Path, "/")
	if _, err := peer.Decode(peerID); err != nil {
		return "", "", fmt.Errorf("keys: id card: bad peer ID: %w", err)
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return "", "", fmt.Errorf("keys: id card: %w", err)
	}
	recipient = q.Get("age")
	if !ValidRecipient(recipient) {
		return "", "", errors.New("keys: id card: bad or missing age recipient")
	}
	return peerID, recipient, nil
}
