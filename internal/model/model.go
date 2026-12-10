// Package model holds the plain data types shared by all meshirc packages.
// It has no dependencies on other meshirc packages.
package model

import (
	"strings"
	"time"
)

// Message kinds.
const (
	KindText   = "text"   // ordinary message
	KindAction = "action" // /me
	KindFile   = "file"   // shared file, see Body.File
	KindInvite = "invite" // DM only: Body.Text holds a meshirc:// invite link
	KindSystem = "system" // local-only notices, never sent over the network
	// KindRekey: channel key rotation, see Body.Rekey. Cached as a message
	// whose Text is a locally made description.
	KindRekey = "rekey"
	// KindBlock: preformatted multi-line text (ASCII art), see block.go.
	// A kind of its own rather than a flag on text: clients that do not
	// know it drop it instead of showing the lines glued into one.
	KindBlock = "block"
	// KindDeleted is never sent: a cached message whose author retracted it
	// (tombstone) becomes a placeholder of this kind, without text or file.
	KindDeleted = "deleted"
	// KindTopic: channel topic (Body.Text; "" clears it). The current topic
	// of a channel is its newest topic entry in model.Cursor order.
	KindTopic = "topic"
	// KindAway is DM only and never cached: the automatic reply of an
	// away user to the first message of each peer, Body.Text = the away
	// message.
	KindAway = "away"
)

// FileRef describes an encrypted file stored in IPFS.
// CID addresses the *ciphertext*; it is decrypted with the channel file key
// of key epoch Epoch.
type FileRef struct {
	CID   string `json:"cid"`
	Name  string `json:"name"`
	Size  int64  `json:"size"` // plaintext size in bytes
	Mime  string `json:"mime,omitempty"`
	Epoch uint64 `json:"epoch,omitempty"` // key epoch of the file key
}

// Rekey announces a new channel key epoch (Body.Kind == KindRekey). It is
// sealed with the key of the previous epoch (Epoch-1), so only holders of
// that key learn who got the new one.
type Rekey struct {
	Epoch uint64 `json:"epoch"`
	// Keys maps the peer ID of every member that gets the new key to the
	// new epoch secret sealed with age to that member's recipient
	// (keys.SealSecret). The author keeps the secret locally.
	Keys map[string]string `json:"keys"`
	// Removed lists the peer IDs the author excluded (informational).
	Removed []string `json:"removed,omitempty"`
}

// Body is the plaintext payload of a log entry (channels) or a direct message.
// On the wire it is JSON, then sealed with the channel message key (channels)
// or carried over an already-encrypted libp2p stream (DMs).
type Body struct {
	Kind string    `json:"kind"`
	Nick string    `json:"nick"`
	Text string    `json:"text,omitempty"`
	TS   time.Time `json:"ts"` // author's wall clock
	File *FileRef  `json:"file,omitempty"`
	// Age is the author's age X25519 recipient ("age1…"). Bodies are signed
	// (log entries) or arrive over an authenticated stream (DMs), so this
	// binds the recipient to the author's peer ID.
	Age string `json:"age,omitempty"`
	// Rekey is set for KindRekey.
	Rekey *Rekey `json:"rekey,omitempty"`
	// Away is set in DMs only (never in channel log entries, which are
	// kept forever): the sender's away message, "" = not away.
	Away string `json:"away,omitempty"`
	// Reply is the ID (log entry CID) of the channel message this one
	// answers; text, action and block only, never in DMs. Older clients
	// ignore the field and show a plain message.
	Reply string `json:"reply,omitempty"`
}

// Message is a decrypted, verified message as stored in the local cache and
// shown in the UI.
type Message struct {
	ID     string // log entry CID for channel messages; random id for DMs
	Buffer string // "#chan" for channels, "@<peerID>" for DMs
	Author string // peer ID (string form)
	Nick   string // nick claimed by the author at send time
	Kind   string // one of the Kind* constants
	Text   string
	File   *FileRef
	TS     time.Time // author's wall clock
	Clock  uint64    // lamport clock of the log entry (0 for DMs)
	Mine   bool      // sent by the local node
	// Reply is the ID of the message this one answers ("" = none).
	Reply string
	// Quote is the answered message as cached when this one was loaded or
	// received; nil if it was not cached then (or Reply is "").
	Quote *Quote
}

// Quote is what a reply shows of the message it answers.
type Quote struct {
	Author string // peer ID
	Nick   string
	Kind   string // KindDeleted once its author retracted it
	Text   string
}

// Cursor is a message's position in buffer order. Messages are ordered by
// (Clock, TS, ID): the Lamport clock of the log entry first, so a reply always
// sorts after what its author had seen even if wall clocks disagree; the
// author's wall clock and the ID only break ties between concurrent entries.
// DMs have Clock 0 and so are ordered by TS. The zero Cursor means "none".
type Cursor struct {
	Clock uint64
	TS    time.Time
	ID    string
}

// Cursor returns the ordering key of m.
func (m Message) Cursor() Cursor { return Cursor{Clock: m.Clock, TS: m.TS, ID: m.ID} }

// IsZero reports whether c is the zero Cursor.
func (c Cursor) IsZero() bool { return c.Clock == 0 && c.TS.IsZero() && c.ID == "" }

// Compare returns -1, 0 or +1 as c sorts before, equal to or after d.
func (c Cursor) Compare(d Cursor) int {
	switch {
	case c.Clock < d.Clock:
		return -1
	case c.Clock > d.Clock:
		return 1
	}
	if r := c.TS.Compare(d.TS); r != 0 {
		return r
	}
	return strings.Compare(c.ID, d.ID)
}

// Channel is a joined channel as persisted locally.
type Channel struct {
	Name     string // with leading '#'
	Secret   string // "" means public channel
	JoinedAt time.Time
}

// DMBuffer returns the buffer name for a direct conversation with a peer.
func DMBuffer(peerID string) string { return "@" + peerID }
