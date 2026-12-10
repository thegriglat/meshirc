package chat

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/thegriglat/meshirc/internal/model"
	"github.com/thegriglat/meshirc/internal/store"
)

// NotifyLevel is how much a buffer asks for attention (like weechat's
// notify): NotifyAll counts every message as unread, NotifyMentions only
// mentions and DMs (other messages are mere activity), NotifyNone nothing.
type NotifyLevel string

const (
	NotifyAll      NotifyLevel = "all"
	NotifyMentions NotifyLevel = "mentions"
	NotifyNone     NotifyLevel = "none"
)

// ParseNotifyLevel parses "all", "mentions" or "none" (case-insensitive).
func ParseNotifyLevel(s string) (NotifyLevel, bool) {
	switch l := NotifyLevel(strings.ToLower(strings.TrimSpace(s))); l {
	case NotifyAll, NotifyMentions, NotifyNone:
		return l, true
	}
	return "", false
}

// peerPrefs caches the ignore list and notify levels of the store. Loaded
// on first use.
type peerPrefs struct {
	once    sync.Once
	mu      sync.Mutex
	ignored map[string]bool
	notify  map[string]NotifyLevel // notifyKey(buffer) → level
}

func (c *Client) prefs() *peerPrefs {
	p := &c.pp
	p.once.Do(func() {
		p.ignored = map[string]bool{}
		p.notify = map[string]NotifyLevel{}
		ids, err := c.st.Ignored()
		if err != nil {
			c.logf("chat: load ignore list: %v", err)
		}
		for _, id := range ids {
			p.ignored[id] = true
		}
		lv, err := c.st.NotifyLevels()
		if err != nil {
			c.logf("chat: load notify levels: %v", err)
		}
		for b, l := range lv {
			if nl, ok := ParseNotifyLevel(l); ok {
				p.notify[b] = nl
			}
		}
	})
	return p
}

// isIgnored reports whether messages of peerID are hidden.
func (c *Client) isIgnored(peerID string) bool {
	p := c.prefs()
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ignored[peerID]
}

// Ignore implements PeerBackend.
func (c *Client) Ignore(target string) (string, error) {
	return c.setIgnored(target, true)
}

// Unignore implements PeerBackend.
func (c *Client) Unignore(target string) (string, error) {
	return c.setIgnored(target, false)
}

func (c *Client) setIgnored(target string, on bool) (string, error) {
	var id string
	if pid, err := c.resolvePeer(target); err == nil {
		id = pid.String()
	} else if !on {
		// a nick no longer in use may still name an ignored peer
		id = c.ignoredByName(target)
		if id == "" {
			return "", err
		}
	} else {
		return "", err
	}
	changed, err := c.st.SetIgnored(id, on)
	if err != nil {
		return "", err
	}
	p := c.prefs()
	p.mu.Lock()
	if on {
		p.ignored[id] = true
	} else {
		delete(p.ignored, id)
	}
	p.mu.Unlock()
	if !changed {
		if on {
			return id, fmt.Errorf("%s is already ignored", c.displayNick(id))
		}
		return id, fmt.Errorf("%s is not ignored", c.displayNick(id))
	}
	return id, nil
}

// ignoredByName finds an ignored peer by its last known nick or
// nick·abcd (unique match only).
func (c *Client) ignoredByName(target string) string {
	found := ""
	for _, id := range c.Ignored() {
		n := c.NickOf(id)
		if strings.EqualFold(target, n) || strings.EqualFold(target, n+"·"+shortID(id)) {
			if found != "" {
				return ""
			}
			found = id
		}
	}
	return found
}

// Ignored implements PeerBackend.
func (c *Client) Ignored() []string {
	ids, err := c.st.Ignored()
	if err != nil {
		c.logf("chat: ignore list: %v", err)
	}
	return ids
}

// visible drops the messages of ignored peers.
func (c *Client) visible(msgs []model.Message) []model.Message {
	p := c.prefs()
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.ignored) == 0 {
		return msgs
	}
	out := msgs[:0]
	for _, m := range msgs {
		if !p.ignored[m.Author] {
			out = append(out, m)
		}
	}
	return out
}

// visibleHistory is store.Messages without the messages of ignored peers:
// pages further back until limit visible messages are found or the
// history ends, so a page full of ignored lines is no false "beginning of
// history".
func (c *Client) visibleHistory(buffer string, limit int, before model.Cursor) ([]model.Message, error) {
	if limit <= 0 {
		limit = store.DefaultMessageLimit
	}
	var out []model.Message
	for {
		page, err := c.st.Messages(buffer, limit, before)
		if err != nil {
			return nil, err
		}
		full := len(page) == limit
		if full {
			before = page[0].Cursor()
		}
		out = append(c.visible(page), out...)
		if len(out) >= limit || !full {
			break
		}
	}
	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}

// --- notify levels ---

func notifyKey(buffer string) string {
	if strings.HasPrefix(buffer, "#") {
		return chanKey(buffer)
	}
	return buffer
}

// NotifyLevel implements PeerBackend.
func (c *Client) NotifyLevel(buffer string) NotifyLevel {
	p := c.prefs()
	p.mu.Lock()
	defer p.mu.Unlock()
	if l, ok := p.notify[notifyKey(buffer)]; ok {
		return l
	}
	return NotifyAll
}

// SetNotifyLevel implements PeerBackend.
func (c *Client) SetNotifyLevel(buffer string, level NotifyLevel) (string, error) {
	if _, ok := ParseNotifyLevel(string(level)); !ok {
		return "", fmt.Errorf("unknown notify level %q (all, mentions or none)", level)
	}
	buffer = strings.TrimSpace(buffer)
	switch {
	case buffer == "":
		return "", errors.New("which buffer?")
	case strings.HasPrefix(buffer, "#"):
		name, err := normalizeChannel(buffer)
		if err != nil {
			return "", err
		}
		if ch := c.channel(name); ch != nil {
			name = ch.name
		}
		buffer = name
	default:
		t := strings.TrimPrefix(buffer, "@")
		id, err := peer.Decode(t)
		if err != nil {
			if id, err = c.resolvePeer(t); err != nil {
				return "", err
			}
		}
		buffer = model.DMBuffer(id.String())
	}
	stored := string(level)
	if level == NotifyAll {
		stored = "" // the default: nothing to keep
	}
	if err := c.st.SetNotifyLevel(notifyKey(buffer), stored); err != nil {
		return "", err
	}
	p := c.prefs()
	p.mu.Lock()
	if level == NotifyAll {
		delete(p.notify, notifyKey(buffer))
	} else {
		p.notify[notifyKey(buffer)] = level
	}
	p.mu.Unlock()
	return buffer, nil
}
