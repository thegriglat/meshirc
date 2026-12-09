// Package keys manages the node's age identity and distributes channel
// secrets sealed to other peers' age recipients (see PLAN.md, "Раздача
// ключа канала через age").
package keys

// Identity is the local age X25519 identity, separate from the libp2p key.
type Identity struct {
	// TODO: fields
}

// LoadOrCreate loads the identity from path (an "AGE-SECRET-KEY-1…" line,
// file mode 0600) or generates and stores a new one (atomic write).
func LoadOrCreate(path string) (*Identity, error) { panic("TODO") }

// Recipient returns the public recipient string ("age1…").
func (i *Identity) Recipient() string { panic("TODO") }

// OpenSecret decrypts a value produced by SealSecret for this identity.
func (i *Identity) OpenSecret(sealed string) (string, error) { panic("TODO") }

// SealSecret encrypts secret with age to recipient ("age1…") and returns
// base64url without padding (compact enough for a link). Use armor-free
// binary age output.
func SealSecret(recipient, secret string) (string, error) { panic("TODO") }

// ValidRecipient reports whether s parses as an age X25519 recipient.
func ValidRecipient(s string) bool { panic("TODO") }

// IDCard renders meshirc://id/<peerID>?age=<recipient>.
func IDCard(peerID, recipient string) string { panic("TODO") }

// ParseIDCard parses an ID card, validating the peer ID and recipient.
func ParseIDCard(s string) (peerID, recipient string, err error) { panic("TODO") }
