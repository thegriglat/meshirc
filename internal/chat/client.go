// Package chat is the core: it ties node, mlog, store and crypto together
// into channels, DMs and file sharing, and implements Backend for the UI.
//
// Implemented in phase 2 (see PLAN.md).
package chat

var _ Backend = (*Client)(nil)

// Client implements Backend.
type Client struct {
	Backend // TODO: remove embedding once implemented
}
