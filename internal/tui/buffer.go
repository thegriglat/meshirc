package tui

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/lipgloss"

	"github.com/thegriglat/meshirc/internal/chat"
	"github.com/thegriglat/meshirc/internal/model"
)

// itemKind classifies timeline lines.
type itemKind int

const (
	itemMsg itemKind = iota
	itemNotice
	itemError
	itemTransfer
	itemLink // a link on its own: no prefix, no indent, hard-wrapped at the pane width
)

// item is one logical line of a buffer's timeline.
type item struct {
	kind      itemKind
	ts        time.Time
	msg       *model.Message // itemMsg only
	text      string         // non-message items
	highlight bool
	accepted  bool       // KindInvite: already accepted with /accept or a click
	file      *fileEntry // KindFile: the numbered file (shared by its messages); a /files row: the listed file
	fileBuf   *buffer    // a /files row: the buffer file belongs to (may be another one)
	fileTag   bool       // a /files all row: starts with the buffer title
	summary   *item      // presence.go: the summary of the run this notice starts
	blk       *blockView // KindBlock: lines and fold state (block.go)
	pending   bool       // own channel message sent while nobody was there (netstatus.go)
	top       bool       // stays the first line (the DM header, see verbaVolant)

	// render cache
	cacheW    int
	cacheNick string
	cacheVer  int // file.ver the cache was rendered for
	cache     []string
	layout    *bodyLayout // urls.go: where the cached lines put the body
}

// buffer is one sidebar entry: status, #channel or @peer DM.
type buffer struct {
	name  string // "" status, "#chan", "@peerID"
	title string // what the sidebar shows

	items []*item
	ids   map[string]*item // message ID -> its line (kept after /clear)
	nicks map[string]bool  // seen author nicks (completion)

	public bool // channel without a secret (sidebar shows "pub")

	topic *model.Message // channel topic (Text "" = removed), nil = none (topic.go)

	notify chat.NotifyLevel // "" = all; see notifyLevel (notify.go)

	files      []*fileEntry          // files[i].num == i+1
	fileByCID  map[string]*fileEntry //
	fileMsgs   map[string]*fileEntry // message ID -> its file (to mark it deleted)
	sharedFrom map[string]string     // CID -> local path of an own upload whose message is not shown yet
	xferLines  map[uint64]*item      // transfer ID -> its line, while it is in progress

	unread    int
	activity  bool // non-message lines arrived while not visible
	highlight bool

	scroll        int // wrapped lines scrolled up from the bottom
	loadingOlder  bool
	noMoreHistory bool
}

func newBuffer(name, title string) *buffer {
	return &buffer{name: name, title: title, ids: map[string]*item{}, nicks: map[string]bool{},
		fileByCID: map[string]*fileEntry{}, fileMsgs: map[string]*fileEntry{}, sharedFrom: map[string]string{}, xferLines: map[uint64]*item{}}
}

func (b *buffer) isStatus() bool  { return b.name == "" }
func (b *buffer) isChannel() bool { return strings.HasPrefix(b.name, "#") }
func (b *buffer) isDM() bool      { return strings.HasPrefix(b.name, "@") }

// oldestCursor returns the position of the oldest message item, for paging
// back through history. Without messages it returns a cursor that sorts
// after every message, so the page is the newest one.
func (b *buffer) oldestCursor() model.Cursor {
	for _, it := range b.items {
		if it.kind == itemMsg {
			return it.msg.Cursor()
		}
	}
	return model.Cursor{Clock: math.MaxInt64}
}

// insert adds it and returns its index. Messages are kept in model.Cursor
// order (Lamport clock, then author time, then ID), so a reply never shows
// above what its author had seen even if wall clocks disagree. Other lines
// (notices, errors, transfers) have no clock: they are appended, and a
// message landing next to them is placed among them by timestamp (stable:
// equal timestamps keep arrival order).
func (b *buffer) insert(it *item) int {
	i := len(b.items)
	if it.kind == itemMsg {
		key := it.msg.Cursor()
		// The message goes after the last message that does not sort after
		// it (lo) and before the first one that does (hi); between them
		// there are only non-message lines.
		lo, hi := 0, len(b.items)
		for j := len(b.items) - 1; j >= 0; j-- {
			o := b.items[j]
			if o.kind != itemMsg {
				continue
			}
			if o.msg.Cursor().Compare(key) > 0 {
				hi = j
				continue
			}
			lo = j + 1
			break
		}
		i = hi
		for i > lo && !b.items[i-1].top && b.items[i-1].ts.After(it.ts) {
			i--
		}
	}
	b.items = append(b.items, nil)
	copy(b.items[i+1:], b.items[i:])
	b.items[i] = it
	return i
}

// addMessage inserts m unless its ID is already present. Returns the item or
// nil for duplicates.
func (b *buffer) addMessage(m model.Message, ownNick string) *item {
	if m.ID != "" && b.ids[m.ID] != nil {
		return nil
	}
	mm := m
	it := &item{kind: itemMsg, ts: m.TS, msg: &mm}
	if m.ID != "" {
		b.ids[m.ID] = it
	}
	it.highlight = !m.Mine && mentions(m.Text, ownNick)
	if mm.Kind == model.KindFile && mm.File != nil && mm.File.CID != "" {
		it.file = b.registerFile(&mm)
	}
	if m.Nick != "" && !m.Mine {
		b.nicks[sanitize(m.Nick)] = true
	}
	b.insert(it)
	return it
}

// mentions reports whether text contains nick as a whole word
// (case-insensitive).
func mentions(text, nick string) bool {
	if nick == "" {
		return false
	}
	lt, ln := strings.ToLower(text), strings.ToLower(nick)
	for off := 0; ; {
		i := strings.Index(lt[off:], ln)
		if i < 0 {
			return false
		}
		s, e := off+i, off+i+len(ln)
		if !wordRuneBefore(lt, s) && !wordRuneAt(lt, e) {
			return true
		}
		off = s + 1
	}
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-'
}

func wordRuneBefore(s string, i int) bool {
	if i == 0 {
		return false
	}
	r := []rune(s[:i])
	return isWordRune(r[len(r)-1])
}

func wordRuneAt(s string, i int) bool {
	if i >= len(s) {
		return false
	}
	for _, r := range s[i:] {
		return isWordRune(r)
	}
	return false
}

// sanitize removes terminal control sequences from untrusted text: control
// characters become spaces (newlines/tabs included) so remote peers cannot
// inject escape codes.
func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' {
			return ' '
		}
		if unicode.IsControl(r) || r == ' ' || r == ' ' {
			return -1
		}
		return r
	}, s)
}

// shortID returns the last 4 characters of a peer ID.
func shortID(id string) string {
	if len(id) <= 4 {
		return id
	}
	return id[len(id)-4:]
}

// displayNick renders "nick·abcd".
func displayNick(nick, id string) string {
	nick = sanitize(nick)
	if nick == "" {
		nick = "?"
	}
	if id == "" {
		return nick
	}
	return nick + "·" + shortID(id)
}

// stripShort removes a trailing "·abcd" from a display nick.
func stripShort(n string) string {
	if i := strings.LastIndex(n, "·"); i > 0 {
		return n[:i]
	}
	return n
}

// humanSize formats a byte count.
func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// wrap soft-wraps plain (unstyled) text to width w; long words are broken.
func wrap(s string, w int) []string {
	if w < 1 {
		w = 1
	}
	if s == "" {
		return []string{""}
	}
	out := strings.Split(lipgloss.NewStyle().Width(w).Render(s), "\n")
	for i := range out {
		out[i] = strings.TrimRight(out[i], " ")
	}
	return out
}

// stripANSI removes CSI sequences produced by our own styles.
func stripANSI(s string) string {
	var b strings.Builder
	in := false
	for _, r := range s {
		switch {
		case in:
			if r >= 0x40 && r <= 0x7e && r != '[' {
				in = false
			}
		case r == 0x1b:
			in = true
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// completionCandidates returns sorted unique nicks for completion.
func completionCandidates(sets ...[]string) []string {
	seen := map[string]bool{}
	var out []string
	for _, set := range sets {
		for _, n := range set {
			n = stripShort(sanitize(n))
			if n == "" || seen[strings.ToLower(n)] {
				continue
			}
			seen[strings.ToLower(n)] = true
			out = append(out, n)
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i]) < strings.ToLower(out[j]) })
	return out
}
