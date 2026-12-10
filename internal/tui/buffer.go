package tui

import (
	"fmt"
	"hash/fnv"
	"math"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/lipgloss"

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

	// render cache
	cacheW    int
	cacheNick string
	cache     []string
}

// buffer is one sidebar entry: status, #channel or @peer DM.
type buffer struct {
	name  string // "" status, "#chan", "@peerID"
	title string // what the sidebar shows

	items []*item
	ids   map[string]bool
	nicks map[string]bool // seen author nicks (completion)

	unread    int
	activity  bool // non-message lines arrived while not visible
	highlight bool

	scroll        int // wrapped lines scrolled up from the bottom
	loadingOlder  bool
	noMoreHistory bool
}

func newBuffer(name, title string) *buffer {
	return &buffer{name: name, title: title, ids: map[string]bool{}, nicks: map[string]bool{}}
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
		for i > lo && b.items[i-1].ts.After(it.ts) {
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
	if m.ID != "" {
		if b.ids[m.ID] {
			return nil
		}
		b.ids[m.ID] = true
	}
	mm := m
	it := &item{kind: itemMsg, ts: m.TS, msg: &mm}
	it.highlight = !m.Mine && mentions(m.Text, ownNick)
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

// --- styles ---

var (
	styleDim       = lipgloss.NewStyle().Foreground(lipgloss.Color("244"))
	styleErr       = lipgloss.NewStyle().Foreground(lipgloss.Color("9"))
	styleHighlight = lipgloss.NewStyle().Foreground(lipgloss.Color("11")).Bold(true)
	styleFile      = lipgloss.NewStyle().Foreground(lipgloss.Color("14"))
	styleSep       = lipgloss.NewStyle().Foreground(lipgloss.Color("240"))
	styleBar       = lipgloss.NewStyle().Background(lipgloss.Color("236")).Foreground(lipgloss.Color("252"))
	styleCurBuf    = lipgloss.NewStyle().Reverse(true)
	styleHLBuf     = lipgloss.NewStyle().Foreground(lipgloss.Color("13")).Bold(true)
	styleUnreadBuf = lipgloss.NewStyle().Bold(true)
	styleActBuf    = lipgloss.NewStyle().Foreground(lipgloss.Color("250"))

	nickPalette = []string{"1", "2", "3", "4", "5", "6", "9", "10", "12", "13", "14", "33", "39", "70", "105", "130", "166", "172", "202", "208"}
)

func nickStyle(authorID string, mine bool) lipgloss.Style {
	h := fnv.New32a()
	_, _ = h.Write([]byte(authorID))
	s := lipgloss.NewStyle().Foreground(lipgloss.Color(nickPalette[h.Sum32()%uint32(len(nickPalette))]))
	if mine {
		s = s.Bold(true)
	}
	return s
}

const nickCol = 14 // nick column width when the pane is wide enough

// render returns the wrapped, styled lines of it for width w.
func (it *item) render(w int, ownNick string) []string {
	if w < 1 {
		w = 1
	}
	if it.cache != nil && it.cacheW == w && it.cacheNick == ownNick {
		return it.cache
	}
	if it.kind == itemLink {
		it.cache, it.cacheW, it.cacheNick = renderLink(it.text, w), w, ownNick
		return it.cache
	}
	ts := it.ts.Local().Format("15:04")
	var prefix, body string
	var bodyStyle lipgloss.Style

	switch it.kind {
	case itemMsg:
		m := it.msg
		nick := displayNick(m.Nick, m.Author)
		ns := nickStyle(m.Author, m.Mine)
		switch m.Kind {
		case model.KindAction:
			prefix = ts + " " + styleDim.Render("*") + " "
			body = nick + " " + sanitize(m.Text)
			bodyStyle = lipgloss.NewStyle().Italic(true)
		default:
			pad := ""
			if w >= 50 {
				if n := lipgloss.Width(nick); n < nickCol {
					pad = strings.Repeat(" ", nickCol-n)
				}
			}
			prefix = ts + " " + pad + ns.Render(nick) + " " + styleSep.Render("│") + " "
			switch m.Kind {
			case model.KindFile:
				body = fileLine(m.File)
				bodyStyle = styleFile
			case model.KindInvite:
				link := sanitize(m.Text)
				body = "invites you: " + link + "  — /join " + link
				bodyStyle = styleFile
			case model.KindSystem:
				body = sanitize(m.Text)
				bodyStyle = styleDim
			default:
				body = sanitize(m.Text)
			}
		}
	case itemNotice:
		prefix = ts + " " + styleDim.Render("--") + " "
		body, bodyStyle = it.text, styleDim
	case itemError:
		prefix = ts + " " + styleErr.Render("!!") + " "
		body, bodyStyle = it.text, styleErr
	case itemTransfer:
		prefix = ts + " " + styleFile.Render("⇅") + " "
		body, bodyStyle = it.text, styleFile
	}
	if it.highlight {
		bodyStyle = styleHighlight
	}

	pw := lipgloss.Width(prefix)
	indent := pw
	if w-pw < 12 {
		indent = 0
	}
	var lines []string
	if indent > 0 {
		for i, l := range wrap(body, w-indent) {
			if i == 0 {
				lines = append(lines, prefix+bodyStyle.Render(l))
			} else {
				lines = append(lines, strings.Repeat(" ", indent)+bodyStyle.Render(l))
			}
		}
	} else {
		// too narrow for a hanging indent: wrap the prefix together with
		// the body, unstyled prefix to keep wrapping exact.
		plain := stripANSI(prefix) + body
		for _, l := range wrap(plain, w) {
			lines = append(lines, bodyStyle.Render(l))
		}
	}
	it.cache, it.cacheW, it.cacheNick = lines, w, ownNick
	return lines
}

// renderLink splits link into chunks of exactly w cells (the last may be
// shorter) starting at column 0, so selecting the rows copies the whole link
// with nothing inserted but line breaks.
func renderLink(link string, w int) []string {
	var lines []string
	var cur strings.Builder
	cw := 0
	for _, r := range link {
		rw := lipgloss.Width(string(r))
		if cw > 0 && cw+rw > w {
			lines = append(lines, styleFile.Render(cur.String()))
			cur.Reset()
			cw = 0
		}
		cur.WriteRune(r)
		cw += rw
	}
	if cur.Len() > 0 || len(lines) == 0 {
		lines = append(lines, styleFile.Render(cur.String()))
	}
	return lines
}

func fileLine(f *model.FileRef) string {
	if f == nil {
		return "[file] (missing reference)"
	}
	cid := sanitize(f.CID)
	short, get := cid, cid
	if len(short) > 10 {
		short = short[:10]
	}
	if len(get) > 16 {
		get = get[:16]
	}
	return fmt.Sprintf("[file] %s (%s) cid:%s  — /get %s", sanitize(f.Name), humanSize(f.Size), short, get)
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
