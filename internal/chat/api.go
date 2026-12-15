package chat

import (
	"context"

	"github.com/thegriglat/meshirc/internal/model"
)

// EventType enumerates events the backend pushes to the UI.
type EventType int

const (
	EvMessage  EventType = iota // Msg is set: new message (live or from history sync)
	EvNotice                    // Buffer ("" = status buffer) + Text: informational line
	EvError                     // Buffer + Text: error line
	EvJoined                    // Buffer: channel joined (open a buffer)
	EvParted                    // Buffer: channel left (close the buffer)
	EvDMOpened                  // Buffer ("@peer") + Text (nick): DM buffer should exist
	EvPeers                     // Buffer + Count: topic peers online (0 = searching); Buffer "" = meshirc peers, Net set
	EvNick                      // Text: own nick changed
	EvTransfer                  // Buffer + Text (+ Xfer): file transfer start / progress / completion line
	// EvDeleted: Buffer + Msg: a cached message was retracted by its author;
	// Msg is the placeholder (same ID, Kind model.KindDeleted, no text/file)
	// that replaces it.
	EvDeleted
	// EvPresence: Buffer ("@peer") + Count (1 online, 0 offline): whether a
	// DM peer is connected right now changed (see PeerOnline).
	EvPresence
	// EvTopic: Buffer + Msg: the current topic of a channel changed (set
	// live or learnt from history). Msg is the topic message (kind
	// model.KindTopic; Text "" = cleared). The timeline line comes
	// separately as EvMessage.
	EvTopic
	// EvAway: the away state of peer Text changed (PeerAway has the new
	// one; Text == SelfID for the own state, see SetAway). Buffer is
	// where it was learned ("#chan", "@peer") or "".
	EvAway
)

// TransferState is the phase of a file transfer reported in Event.Xfer.
type TransferState int

const (
	XferActive TransferState = iota // started or in progress: Done of Total bytes
	XferDone                        // finished: CID and Path are set
	XferFailed                      // failed: Err is set (comes with EvError)
)

// Transfer describes a file transfer for UIs that show it in place rather
// than as text lines. It rides on EvTransfer (XferActive, XferDone) and on
// the EvError of a failed transfer (XferFailed); Event.Text keeps the
// human-readable line for both.
type Transfer struct {
	ID     uint64 // unique per transfer within a Client: all events of one transfer share it
	Upload bool   // true: Share; false: Get
	CID    string // root CID of the file; for an upload set only once XferDone
	Name   string // file name (sanitized for downloads)
	State  TransferState
	Done   int64  // bytes transferred so far
	Total  int64  // expected plaintext size (FileRef.Size)
	Path   string // XferDone: where the download was saved / the shared local file
	Err    string // XferFailed: the reason
}

// Percent is Done/Total in whole percent, clamped to 0..100 (100 for an
// empty file).
func (t Transfer) Percent() int {
	if t.Total <= 0 {
		return 100
	}
	return int(min(max(t.Done*100/t.Total, 0), 100))
}

// Event is pushed from the backend to the UI.
type Event struct {
	Type   EventType
	Buffer string
	Text   string
	Count  int
	Msg    *model.Message
	Xfer   *Transfer  // EvTransfer, and EvError of a failed transfer; nil otherwise
	Net    *NetStatus // EvPeers with Buffer ""; nil otherwise
}

// Backend is everything the UI needs. Implemented by *Client; the TUI
// tests use a fake. All methods are safe for concurrent use; long
// operations (file transfer) return quickly and report via events.
//
// Rules the UI relies on:
//   - The UI never echoes locally: every message the user sends (channel or
//     DM) comes back as EvMessage with Msg.Mine = true.
//   - Join, Create and JoinLink all emit EvJoined for the channel.
//   - Nick, SelfID, NickOf, Who and IDCard never block (memory only).
//     NickOf returns the bare nick (no "·abcd" suffix); the UI adds it.
//
// Buffer naming: "#chan" for channels, "@<peerID>" for DMs, "" for status.
type Backend interface {
	Events() <-chan Event

	PeerBackend // /whois, /ignore, /notify (whois.go)

	Nick() string
	SetNick(nick string) error
	SelfID() string

	// Join joins a channel. secret "" = public channel.
	Join(ctx context.Context, channel, secret string) error
	// Create joins a new private channel with a random secret and returns
	// its invite link.
	Create(ctx context.Context, channel string) (link string, err error)
	// JoinLink joins via a meshirc:// invite link.
	JoinLink(ctx context.Context, link string) error
	Part(channel string) error
	Channels() []model.Channel
	// InviteLink returns the invite link of a joined channel.
	InviteLink(channel string) (string, error)
	// Invite invites target to channel. target is a nick, peer ID, age
	// recipient ("age1…") or ID card ("meshirc://id/…").
	//   - nick / peer ID: if the peer's age recipient is known, an addressed
	//     invite (secret sealed with age, e=) is sent by DM; otherwise a plain
	//     k= link is sent by DM (the DM stream is already end-to-end
	//     encrypted). Returns link "" on success.
	//   - ID card: an invite addressed to the card's age key is sent by DM
	//     to the card's peer, connecting through the DHT if needed (about
	//     10 s). The peer must be online; otherwise an error, nothing is
	//     queued. Returns link "".
	//   - age recipient: nothing is sent (no peer to send to); the addressed
	//     link is returned for the user to pass on through any messenger.
	Invite(ctx context.Context, target, channel string) (link string, err error)
	// IDCard returns the own ID card: meshirc://id/<peerID>?age=<age1…>.
	IDCard() string

	// Send sends text (kind text, action or block) to a buffer (#chan or
	// @peer). A block is normalized and checked against the block limits
	// (model.CheckBlock) first; the echoed message carries the normalized
	// text.
	Send(ctx context.Context, buffer, kind, text string) error
	// Reply sends text to a channel as an answer to the cached message
	// msgID of that channel (Message.ID): a text message carrying
	// Body.Reply. The echoed message has Reply and Quote set.
	Reply(ctx context.Context, buffer, msgID, text string) error
	// Msg sends a DM to a nick or peer ID; returns the DM buffer name.
	Msg(ctx context.Context, target, text string) (buffer string, err error)

	// Share encrypts and publishes a local file to a channel. Progress and
	// result come as EvTransfer (Xfer.Upload; XferDone carries the CID and
	// the local Path), failure as EvError with Xfer.
	Share(ctx context.Context, buffer, path string) error
	// Get downloads a shared file (CID or unique CID prefix from buffer) into
	// dir ("" = default download dir). Progress/result come as EvTransfer
	// with Xfer (CID, percent, final Path); failure after Get returned as
	// EvError with Xfer.State == XferFailed.
	Get(ctx context.Context, buffer, cidOrPrefix, dir string) error

	// History returns cached messages of a buffer (of a DM: this session's,
	// kept in memory only), oldest→newest in
	// model.Cursor order (see store.Messages for semantics of before; zero
	// = latest).
	History(buffer string, limit int, before model.Cursor) ([]model.Message, error)
	// Files returns the cached file messages (kind file, with a FileRef) of
	// buffer, or of every buffer when buffer is "": grouped by buffer, each
	// oldest→newest in model.Cursor order. Deleted messages are not
	// included.
	Files(buffer string) ([]model.Message, error)
	// Who lists nicks known to be in a channel (topic peers), "nick·abcd".
	Who(channel string) []string
	// NickOf returns the display nick for a peer id.
	NickOf(peerID string) string

	// Network and presence (status.go). ChannelStatus, PeerOnline and
	// NetStatus never block (memory only); changes also arrive as EvPeers
	// and EvPresence, so the UI need not poll.
	//
	// ChannelStatus: peers in the channel's topic right now; searching is
	// true while there are none (discovery through the DHT takes 20-40 s).
	ChannelStatus(channel string) (online int, searching bool)
	// PeerOnline reports whether a peer is connected right now (DMs are
	// delivered only then).
	PeerOnline(peerID string) bool
	NetStatus() NetStatus
	// Members lists everyone known in a channel: self, the topic peers
	// (Online) and the authors of cached messages. Reads the store: call it
	// off the UI thread.
	Members(channel string) []Member

	// Delete retracts an own channel message (by Message.ID) with a
	// tombstone: everyone hides it (EvDeleted) and drops its blocks.
	Delete(ctx context.Context, buffer, msgID string) error
	// Rekey rotates the key of a private channel: a new key epoch whose
	// secret goes, sealed with age, to the known members except exclude
	// (nicks or peer IDs). Excluded members keep reading old messages but
	// not new ones.
	Rekey(ctx context.Context, channel string, exclude []string) (RekeyResult, error)

	// SetTopic sets the topic of a channel ("" clears it): a log entry of
	// kind model.KindTopic sealed like any message. Anyone in the channel
	// may set it; the newest entry in model.Cursor order wins.
	SetTopic(ctx context.Context, channel, text string) error
	// Topic returns the current topic of a joined channel (Text "" =
	// cleared; Nick, Author, TS say who set it and when); ok is false if
	// none was ever seen. Never blocks (memory only).
	Topic(channel string) (topic model.Message, ok bool)
	// Query resolves a nick ("nick", "nick·abcd") or peer ID like Msg and
	// returns its DM buffer without sending anything.
	Query(target string) (buffer string, err error)

	// SetAway marks the user away with a message ("" = back). Not kept
	// across restarts. While away, the first DM from each peer is answered
	// once with an automatic KindAway reply, and channel members are told
	// (sealed with the channel key, outside the log). Emits EvAway.
	SetAway(ctx context.Context, text string) error
	// Away returns the own away message, "" when not away.
	Away() string
	// PeerAway returns a peer's away message as last learned from a
	// shared channel or a DM; ok is false when the peer is not known to
	// be away. Memory only.
	PeerAway(peerID string) (text string, ok bool)

	// Ping measures the round trip to target (nick, nick·abcd or peer ID).
	// Without a connection it returns the peer in the result and an error
	// matching ErrNotConnected, unless connect is set: then it first tries
	// to connect (about 10 s; failure again matches ErrNotConnected).
	Ping(ctx context.Context, target string, connect bool) (PingResult, error)
	// Retry searches the DHT rendezvous of channel ("" = every joined
	// channel) for peers now instead of waiting for the timer, and returns
	// how many distinct peers were found. Blocks up to about 30 s.
	// ErrNoDHT without the DHT.
	Retry(ctx context.Context, channel string) (int, error)

	// Setting returns the effective value of a user setting (SettingKeys;
	// the default when unset). Memory only.
	Setting(key string) (string, error)
	// SetSetting validates, persists and applies a setting and returns the
	// value as stored; value "" resets it to the default.
	SetSetting(key, value string) (string, error)

	Close() error
}
