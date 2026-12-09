// Package invite encodes and parses meshirc:// invite links.
//
// Format: meshirc://join/<channel without '#', path-escaped>?k=<secret>&p=<peerID>
// k is omitted for public channels; p (inviter peer ID, a discovery hint) is
// optional.
package invite

// Invite is a parsed invite link.
type Invite struct {
	Channel string // with leading '#'
	Secret  string // "" for public channels
	Inviter string // peer ID string, may be ""
}

// String renders the invite link.
func (i Invite) String() string {
	panic("TODO")
}

// Parse parses an invite link. It validates the scheme, host ("join"),
// channel name (non-empty, no spaces/commas/control chars, at most 64 bytes)
// and, if present, that p is a valid libp2p peer ID.
func Parse(s string) (Invite, error) {
	panic("TODO")
}
