// Package crypto implements channel key derivation and symmetric encryption
// of messages and files. Everything here is pure and deterministic given the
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

// NewEncryptReader returns a reader yielding the encrypted form of src.
// Format (STREAM construction, like age):
//
//	header: magic "MIRCF1" || 16-byte random salt
//	chunks: XChaCha20-Poly1305 over 64 KiB plaintext chunks; the per-file key
//	        is HKDF(key, salt); nonce = 23-byte big-endian counter || last flag
//	        (0x01 for the final chunk, else 0x00).
//
// The final chunk may be empty (for empty input or exact multiples of 64 KiB).
func NewEncryptReader(key [KeySize]byte, src io.Reader) (io.Reader, error) {
	panic("TODO")
}

// NewDecryptReader reverses NewEncryptReader. Reads return an error on any
// tampering, reordering or truncation (missing final chunk).
func NewDecryptReader(key [KeySize]byte, src io.Reader) (io.Reader, error) {
	panic("TODO")
}
