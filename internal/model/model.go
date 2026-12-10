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
)

// FileRef describes an encrypted file stored in IPFS.
// CID addresses the *ciphertext*; it is decrypted with the channel file key.
type FileRef struct {
	CID  string `json:"cid"`
	Name string `json:"name"`
	Size int64  `json:"size"` // plaintext size in bytes
	Mime string `json:"mime,omitempty"`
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
