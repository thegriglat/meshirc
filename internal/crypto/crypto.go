// Package crypto implements channel key derivation and symmetric encryption
// of messages (XChaCha20-Poly1305 AEAD) and files (age format). Everything here is pure and deterministic given the
// inputs (except nonces), so it is unit-testable without a network.
package crypto

import "io"

// KeySize is the size of every symmetric key (XChaCha20-Poly1305).
const KeySize = 32

// ChannelKeys are all values derived from a channel name + secret.
// Derivation: ikm = secret if non-empty, else "public:" + name;
// salt = "meshirc/v1/" + name; HKDF-SHA256 with info labels
// "topic", "msg", "file", "rdv".
type ChannelKeys struct {
	Topic      string        // gossipsub topic: "meshirc/v1/" + hex(HKDF(..,"topic"))[:32]
	Rendezvous string        // DHT discovery namespace: "meshirc/v1/rdv/" + hex(HKDF(..,"rdv"))[:32]
	MsgKey     [KeySize]byte // seals log entry bodies
	FileKey    [KeySize]byte // encrypts files before they go to IPFS
}

// DeriveChannelKeys derives all channel keys. name includes the leading '#'
// and is lowercased before use so "#Devs" and "#devs" are the same channel.
func DeriveChannelKeys(name, secret string) ChannelKeys {
	panic("TODO")
}

// NewSecret returns a fresh random channel secret: 32 random bytes,
// base64url without padding.
func NewSecret() string {
	panic("TODO")
}

// Seal encrypts plaintext with XChaCha20-Poly1305 and a random 24-byte nonce.
// Output: nonce || ciphertext. ad is authenticated but not encrypted.
func Seal(key [KeySize]byte, plaintext, ad []byte) ([]byte, error) {
	panic("TODO")
}

// Open reverses Seal. It returns an error if authentication fails.
func Open(key [KeySize]byte, sealed, ad []byte) ([]byte, error) {
	panic("TODO")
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
// The payload (STREAM, 64 KiB chunks, truncation detection) is age's own.
// PSKRecipient / PSKIdentity implement age.Recipient / age.Identity.

// PSKRecipient wraps age file keys with a channel FileKey.
type PSKRecipient struct{ Key [KeySize]byte }

// PSKIdentity unwraps "meshirc-psk" stanzas with a channel FileKey.
type PSKIdentity struct{ Key [KeySize]byte }

// NewEncryptReader returns a reader yielding the age-encrypted form of src
// (runs age.Encrypt in a goroutine over an io.Pipe; errors surface on Read).
func NewEncryptReader(key [KeySize]byte, src io.Reader) (io.Reader, error) {
	panic("TODO")
}

// NewDecryptReader reverses NewEncryptReader using age.Decrypt with
// PSKIdentity. Reads fail on tampering or truncation; a wrong key fails
// immediately with an error wrapping *age.NoIdentityMatchError.
func NewDecryptReader(key [KeySize]byte, src io.Reader) (io.Reader, error) {
	panic("TODO")
}
