package chat

import (
	"slices"

	"github.com/thegriglat/meshirc/internal/model"
	"github.com/thegriglat/meshirc/internal/store"
)

// maxDMHistory bounds the in-memory scrollback of one DM buffer.
const maxDMHistory = 1000

// keepDM adds a DM to the scrollback of its buffer. DMs are never written
// to disk: like a spoken conversation they live only while the program
// runs, so after a restart there is no DM history.
func (c *Client) keepDM(m model.Message) {
	c.mu.Lock()
	defer c.mu.Unlock()
	h := c.dmHist[m.Buffer]
	i, _ := slices.BinarySearchFunc(h, m.Cursor(), func(x model.Message, k model.Cursor) int {
		return x.Cursor().Compare(k)
	})
	h = slices.Insert(h, i, m)
	if len(h) > maxDMHistory {
		h = slices.Delete(h, 0, len(h)-maxDMHistory)
	}
	c.dmHist[m.Buffer] = h
}

// dmHistory is History for a DM buffer (same semantics as store.Messages).
func (c *Client) dmHistory(buffer string, limit int, before model.Cursor) []model.Message {
	if limit <= 0 {
		limit = store.DefaultMessageLimit
	}
	c.mu.Lock()
	h := c.dmHist[buffer]
	if !before.IsZero() {
		i, _ := slices.BinarySearchFunc(h, before, func(x model.Message, k model.Cursor) int {
			return x.Cursor().Compare(k)
		})
		h = h[:i]
	}
	h = slices.Clone(h)
	c.mu.Unlock()
	out := c.visible(h)
	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}
