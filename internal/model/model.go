// Package model holds the plain data types shared by all meshirc packages.
// It has no dependencies on other meshirc packages.
package model

import "time"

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

// Channel is a joined channel as persisted locally.
type Channel struct {
	Name     string // with leading '#'
	Secret   string // "" means public channel
	JoinedAt time.Time
}

// DMBuffer returns the buffer name for a direct conversation with a peer.
func DMBuffer(peerID string) string { return "@" + peerID }
