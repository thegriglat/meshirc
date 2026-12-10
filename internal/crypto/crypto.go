// Package crypto implements channel key derivation and symmetric encryption
// of messages (XChaCha20-Poly1305 AEAD) and files (age format). Everything here is pure and deterministic given the
// inputs (except nonces), so it is unit-testable without a network.
package crypto

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"filippo.io/age"
	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/hkdf"
)

// KeySize is the size of every symmetric key (XChaCha20-Poly1305).
const KeySize = 32

// ChannelKeys are all values derived from a channel name + secret.
// Derivation: ikm = secret if non-empty, else "public:" + name;
// salt = "meshirc/v1/" + name; HKDF-SHA256 with info labels
// "topic", "msg", "file" and, for the DHT rendezvous, "rdv<day>" (see
// RendezvousDay). (name is lowercased first, see DeriveChannelKeys.)
type ChannelKeys struct {
	Topic   string        // gossipsub topic: "meshirc/v1/" + hex(HKDF(..,"topic"))[:32]
	MsgKey  [KeySize]byte // seals log entry bodies
	FileKey [KeySize]byte // encrypts files before they go to IPFS

	// prk is HKDF-Extract(salt, ikm): HKDF(ikm, salt, info) is
	// HKDF-Expand(prk, info), so keeping it is enough to derive the
	// per-day rendezvous namespaces later.
	prk [sha256.Size]byte
}

// rdvPrefix prefixes every rendezvous namespace.
const rdvPrefix = "meshirc/v1/rdv/"

// RdvDay returns the UTC day number of t (days since 1970-01-01 UTC), the
// unit in which rendezvous namespaces rotate.
func RdvDay(t time.Time) int64 {
	s := t.Unix()
	d := s / 86400
	if s%86400 < 0 {
		d-- // floor for times before 1970
	}
	return d
}

// RendezvousDay returns the DHT discovery namespace of the channel for UTC
// day number day: "meshirc/v1/rdv/" + hex(HKDF(..,"rdv"+decimal(day)))[:32].
// The namespace changes every day, so DHT nodes cannot link the peers that
// meet on one channel across days.
func (k ChannelKeys) RendezvousDay(day int64) string {
	b := k.expand("rdv" + strconv.FormatInt(day, 10))
	return rdvPrefix + hex.EncodeToString(b[:])[:32]
}

// Rendezvous returns the namespaces to advertise and look up at time now:
// the current UTC day first, then the previous one, so peers whose clocks
// straddle midnight (or that started yesterday and still advertise there)
// keep finding each other.
func (k ChannelKeys) Rendezvous(now time.Time) []string {
	d := RdvDay(now)
	return []string{k.RendezvousDay(d), k.RendezvousDay(d - 1)}
}

func (k ChannelKeys) expand(info string) [KeySize]byte {
	var out [KeySize]byte
	r := hkdf.Expand(sha256.New, k.prk[:], []byte(info))
	if _, err := io.ReadFull(r, out[:]); err != nil {
		panic("crypto: hkdf: " + err.Error()) // cannot happen for 32 bytes
	}
	return out
}

// DeriveChannelKeys derives all channel keys. name includes the leading '#'
// and is lowercased before use so "#Devs" and "#devs" are the same channel.
func DeriveChannelKeys(name, secret string) ChannelKeys {
	name = strings.ToLower(name)
	ikm := []byte(secret)
	if secret == "" {
		ikm = []byte("public:" + name)
	}
	salt := []byte("meshirc/v1/" + name)
	var k ChannelKeys
	copy(k.prk[:], hkdf.Extract(sha256.New, ikm, salt))
	topic := k.expand("topic")
	k.Topic = "meshirc/v1/" + hex.EncodeToString(topic[:])[:32]
	k.MsgKey = k.expand("msg")
	k.FileKey = k.expand("file")
	return k
}

// MinSecretBytes is the least entropy CheckSecret accepts for a typed-in
// channel secret (128 bits).
const MinSecretBytes = 16

// ErrWeakSecret is returned by CheckSecret.
var ErrWeakSecret = errors.New("secret too weak: only generated secrets are accepted " +
	"(base64url, at least 128 bits); use /create for a new private channel or join by its link")

// CheckSecret accepts only secrets in the form NewSecret makes: unpadded
// base64url of at least MinSecretBytes random bytes. A secret typed by a
// person is cheap to brute-force offline (the channel topic and rendezvous
// are derived from it with a fast hash), so it is refused rather than
// estimated.
func CheckSecret(s string) error {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(b) < MinSecretBytes {
		return ErrWeakSecret
	}
	return nil
}

// NewSecret returns a fresh random channel secret: 32 random bytes,
// base64url without padding.
func NewSecret() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("crypto: rand: " + err.Error()) // crypto/rand does not fail on supported platforms
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// ErrOpen is returned by Open when the input is malformed or fails
// authentication.
var ErrOpen = errors.New("crypto: message authentication failed")

// Seal encrypts plaintext with XChaCha20-Poly1305 and a random 24-byte nonce.
// Output: nonce || ciphertext. ad is authenticated but not encrypted.
func Seal(key [KeySize]byte, plaintext, ad []byte) ([]byte, error) {
	aead, err := chacha20poly1305.NewX(key[:])
	if err != nil {
		return nil, err
	}
	out := make([]byte, aead.NonceSize(), aead.NonceSize()+len(plaintext)+aead.Overhead())
	if _, err := rand.Read(out); err != nil {
		return nil, err
	}
	return aead.Seal(out, out, plaintext, ad), nil
}

// Open reverses Seal. It returns an error if authentication fails.
func Open(key [KeySize]byte, sealed, ad []byte) ([]byte, error) {
	aead, err := chacha20poly1305.NewX(key[:])
	if err != nil {
		return nil, err
	}
	ns := aead.NonceSize()
	if len(sealed) < ns+aead.Overhead() {
		return nil, ErrOpen
	}
	pt, err := aead.Open(nil, sealed[:ns], sealed[ns:], ad)
	if err != nil {
		return nil, ErrOpen
	}
	return pt, nil
}

// Files use the standard age format (filippo.io/age, https://age-encryption.org/v1)
// so we do not invent a file encryption scheme. age needs a recipient that
// wraps the random per-file key; channels have a symmetric secret, so we use
// a small custom recipient/identity pair:
//
//	stanza type "meshirc-psk", no args,
//	body = XChaCha20-Poly1305(FileKey, nonce=24 random bytes, fileKey),
//	encoded as nonce || ciphertext.
//
// The AEAD additional data is the stanza type ("meshirc-psk"). The payload
// (STREAM, 64 KiB chunks, truncation detection) is age's own.
// PSKRecipient / PSKIdentity implement age.Recipient / age.Identity.
//
// Like age's scrypt recipient, a meshirc-psk recipient must be the only
// recipient of a file: anyone able to unwrap the file key can forge content,
// so mixing it with other recipients would break the "only channel members
// can author this file" property. PSKRecipient enforces this on encryption via
// age.RecipientWithLabels (a random label), and PSKIdentity rejects headers
// that contain a meshirc-psk stanza alongside any other stanza.

// PSKStanzaType is the age recipient stanza type used for channel files.
const PSKStanzaType = "meshirc-psk"

// ageFileKeySize is the size of an age v1 file key.
const ageFileKeySize = 16

// PSKRecipient wraps age file keys with a channel FileKey.
type PSKRecipient struct{ Key [KeySize]byte }

// PSKIdentity unwraps "meshirc-psk" stanzas with a channel FileKey.
type PSKIdentity struct{ Key [KeySize]byte }

var (
	_ age.Recipient           = PSKRecipient{}
	_ age.RecipientWithLabels = PSKRecipient{}
	_ age.Identity            = PSKIdentity{}
)

// Wrap implements age.Recipient.
func (r PSKRecipient) Wrap(fileKey []byte) ([]*age.Stanza, error) {
	body, err := Seal(r.Key, fileKey, []byte(PSKStanzaType))
	if err != nil {
		return nil, err
	}
	return []*age.Stanza{{Type: PSKStanzaType, Body: body}}, nil
}

// WrapWithLabels implements age.RecipientWithLabels. The random label makes
// age.Encrypt refuse to combine this recipient with any other one; the
// "postquantum" label reflects that a symmetric recipient is PQ-safe.
func (r PSKRecipient) WrapWithLabels(fileKey []byte) ([]*age.Stanza, []string, error) {
	s, err := r.Wrap(fileKey)
	if err != nil {
		return nil, nil, err
	}
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return nil, nil, err
	}
	return s, []string{hex.EncodeToString(random), "postquantum"}, nil
}

// Unwrap implements age.Identity. Stanzas of other types, or a meshirc-psk
// stanza sealed under a different key, yield an error wrapping
// age.ErrIncorrectIdentity; malformed meshirc-psk stanzas are fatal.
func (i PSKIdentity) Unwrap(stanzas []*age.Stanza) ([]byte, error) {
	for _, s := range stanzas {
		if s.Type == PSKStanzaType && len(stanzas) != 1 {
			return nil, errors.New("a meshirc-psk recipient must be the only one")
		}
	}
	for _, s := range stanzas {
		if s.Type != PSKStanzaType {
			continue
		}
		if len(s.Args) != 0 {
			return nil, errors.New("invalid meshirc-psk recipient block: unexpected arguments")
		}
		if len(s.Body) != chacha20poly1305.NonceSizeX+ageFileKeySize+chacha20poly1305.Overhead {
			return nil, errors.New("invalid meshirc-psk recipient block: bad body length")
		}
		fileKey, err := Open(i.Key, s.Body, []byte(PSKStanzaType))
		if err != nil {
			return nil, fmt.Errorf("%w: meshirc-psk key mismatch", age.ErrIncorrectIdentity)
		}
		return fileKey, nil
	}
	return nil, fmt.Errorf("%w: file is not meshirc-psk encrypted", age.ErrIncorrectIdentity)
}

// NewEncryptReader returns a reader yielding the age-encrypted form of src.
// It uses age.EncryptReader, which encrypts lazily as the result is read: no
// goroutine or pipe is involved, so abandoning the reader leaks nothing.
// Errors from src surface on Read.
func NewEncryptReader(key [KeySize]byte, src io.Reader) (io.Reader, error) {
	return age.EncryptReader(src, PSKRecipient{Key: key})
}

// NewDecryptReader reverses NewEncryptReader using age.Decrypt with
// PSKIdentity. Reads fail on tampering or truncation; a wrong key fails
// immediately with an error wrapping *age.NoIdentityMatchError.
func NewDecryptReader(key [KeySize]byte, src io.Reader) (io.Reader, error) {
	return age.Decrypt(src, PSKIdentity{Key: key})
}

// NewDecryptReaderKeys is NewDecryptReader trying each key in turn (a key
// epoch may have several keys after concurrent rekeys).
func NewDecryptReaderKeys(keys [][KeySize]byte, src io.Reader) (io.Reader, error) {
	if len(keys) == 0 {
		return nil, errors.New("crypto: no file key")
	}
	ids := make([]age.Identity, len(keys))
	for i, k := range keys {
		ids[i] = PSKIdentity{Key: k}
	}
	return age.Decrypt(src, ids...)
}
