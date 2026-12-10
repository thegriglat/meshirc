package tui

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// Message text markup, applied when a body is rendered: http(s) URLs
// (underlined, clickable: opened in the browser), `code` (own colours, the
// backticks dimmed), the user's own nick (bold) and #channel mentions
// (chanlink.go). Spans are found on the whole body, and the body is wrapped
// into byte ranges of it, so a URL broken over several rows is still one
// span: a click on any of its rows opens all of it.

type spanKind int

const (
	spanURL spanKind = iota
	spanCode
	spanTick // a backtick around code
	spanNick
	spanChan
)

// span is a marked byte range [start, end) of a body.
type span struct {
	start, end int
	kind       spanKind
}

// urlTrail is punctuation dropped from the end of a URL ("see http://x.").
const urlTrail = ".,;:!?'\"*"

// urlSpans returns the byte ranges of http:// and https:// URLs in s. A URL
// starts at a word boundary and runs to the next space; trailing punctuation
// is dropped, and so are closing brackets that have no opening one inside
// the URL ("(see http://x/a_(b))" keeps "_(b)", not the last ")").
func urlSpans(s string) [][2]int {
	var out [][2]int
	for i := 0; i < len(s); {
		j := indexFold(s[i:], "http")
		if j < 0 {
			break
		}
		st := i + j
		rest := s[st:]
		var n int
		switch {
		case hasPrefixFold(rest, "https://"):
			n = len("https://")
		case hasPrefixFold(rest, "http://"):
			n = len("http://")
		}
		if n == 0 || (st > 0 && isWordByte(s[st-1])) {
			i = st + 4
			continue
		}
		e := st + n
		for e < len(s) {
			r, sz := utf8.DecodeRuneInString(s[e:])
			if unicode.IsSpace(r) || r == '<' || r == '>' || r == '`' || r == '"' {
				break
			}
			e += sz
		}
		e = trimURL(s, st+n, e)
		if e > st+n {
			out = append(out, [2]int{st, e})
		}
		i = max(e, st+n)
	}
	return out
}

// trimURL drops trailing punctuation and unbalanced closing brackets from
// s[:e] (body starting at from).
func trimURL(s string, from, e int) int {
	pairs := map[byte]byte{')': '(', ']': '[', '}': '{'}
	for e > from {
		c := s[e-1]
		if strings.IndexByte(urlTrail, c) >= 0 {
			e--
			continue
		}
		if open, ok := pairs[c]; ok && strings.Count(s[from:e], string(open)) < strings.Count(s[from:e], string(c)) {
			e--
			continue
		}
		break
	}
	return e
}

func isWordByte(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func hasPrefixFold(s, p string) bool { return len(s) >= len(p) && strings.EqualFold(s[:len(p)], p) }

// indexFold is strings.Index for an ASCII lowercase needle, ignoring case.
func indexFold(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if strings.EqualFold(s[i:i+len(sub)], sub) {
			return i
		}
	}
	return -1
}

// codeSpans returns `code` spans of s: the content and its two backticks.
// An unpaired backtick is plain text.
func codeSpans(s string) []span {
	var out []span
	for i := 0; i < len(s); i++ {
		if s[i] != '`' {
			continue
		}
		j := strings.IndexByte(s[i+1:], '`')
		if j < 0 {
			break
		}
		j += i + 1
		if j > i+1 {
			out = append(out, span{i, i + 1, spanTick}, span{i + 1, j, spanCode}, span{j, j + 1, spanTick})
		}
		i = j // "``" is skipped whole
	}
	return out
}

// nickSpans returns the whole-word occurrences of nick in s
// (case-insensitive), like mentions.
func nickSpans(s, nick string) [][2]int {
	if nick == "" {
		return nil
	}
	var out [][2]int
	for i := 0; i+len(nick) <= len(s); i++ {
		if !strings.EqualFold(s[i:i+len(nick)], nick) {
			continue
		}
		if !wordRuneBefore(s, i) && !wordRuneAt(s, i+len(nick)) {
			out = append(out, [2]int{i, i + len(nick)})
			i += len(nick) - 1
		}
	}
	return out
}

// bodySpans marks up a message body: code first, then URLs, channels and
// the own nick where they do not overlap anything marked before. Sorted.
func bodySpans(s, ownNick string) []span {
	out := codeSpans(s)
	free := func(a, b int) bool {
		for _, sp := range out {
			if a < sp.end && sp.start < b {
				return false
			}
		}
		return true
	}
	addAll := func(rs [][2]int, k spanKind) {
		for _, r := range rs {
			if free(r[0], r[1]) {
				out = append(out, span{r[0], r[1], k})
			}
		}
	}
	addAll(urlSpans(s), spanURL)
	addAll(chanSpans(s), spanChan)
	addAll(nickSpans(s, ownNick), spanNick)
	sort.Slice(out, func(i, j int) bool { return out[i].start < out[j].start })
	return out
}

// spanStyle is the style of a span on a line drawn with base.
func spanStyle(k spanKind, base lipgloss.Style, highlight bool) lipgloss.Style {
	switch k {
	case spanURL:
		return styleURL
	case spanCode:
		return styleCode
	case spanTick:
		return styleDim
	case spanChan:
		return styleChan
	}
	if highlight {
		return base.Bold(true).Underline(true)
	}
	return base.Bold(true)
}

// renderRange renders s[r[0]:r[1]] with base, marked spans in their styles.
func renderRange(s string, r [2]int, spans []span, base lipgloss.Style, highlight bool) string {
	var b strings.Builder
	pos := r[0]
	for _, sp := range spans {
		a, e := max(sp.start, r[0]), min(sp.end, r[1])
		if a >= e {
			continue
		}
		if a > pos {
			b.WriteString(base.Render(s[pos:a]))
		}
		b.WriteString(spanStyle(sp.kind, base, highlight).Render(s[a:e]))
		pos = e
	}
	if pos < r[1] || b.Len() == 0 {
		b.WriteString(base.Render(s[pos:r[1]]))
	}
	return b.String()
}

// wrapRanges word-wraps s to width w and returns each line as a byte range
// of s. Lines break at spaces (dropped at the break); a word that does not
// fit starts a new line, and one wider than w is broken at the width.
func wrapRanges(s string, w int) [][2]int {
	if w < 1 {
		w = 1
	}
	var out [][2]int
	start, cw := 0, 0 // current line start, its width
	lineEnd := func(e int) int {
		for e > start && s[e-1] == ' ' {
			e--
		}
		return e
	}
	i := 0
	for i < len(s) {
		if s[i] == ' ' {
			if cw == 0 && start == i && len(out) > 0 {
				i++ // no leading spaces on continuation lines
				start = i
				continue
			}
			if cw+1 > w {
				out = append(out, [2]int{start, lineEnd(i)})
				i++
				start, cw = i, 0
				continue
			}
			cw++
			i++
			continue
		}
		// a word: s[i:j]
		j := i
		for j < len(s) && s[j] != ' ' {
			j++
		}
		ww := lipgloss.Width(s[i:j])
		if cw > 0 && cw+ww > w {
			out = append(out, [2]int{start, lineEnd(i)})
			start, cw = i, 0
		}
		for k := i; k < j; {
			r, sz := utf8.DecodeRuneInString(s[k:])
			rw := lipgloss.Width(string(r))
			if cw > 0 && cw+rw > w {
				out = append(out, [2]int{start, lineEnd(k)})
				start, cw = k, 0
			}
			cw += rw
			k += sz
		}
		i = j
	}
	if start < len(s) || len(out) == 0 {
		out = append(out, [2]int{start, lineEnd(len(s))})
	}
	return out
}

// bodyLayout is how a rendered item placed its text, for hit-testing.
type bodyLayout struct {
	text   string   // the wrapped text
	ranges [][2]int // line i shows text[ranges[i][0]:ranges[i][1]]
	col    int      // screen column of the text on every line
	spans  []span
}

// spanAt returns the span of kind k under column x of line row of it, or
// "".
func (it *item) spanAt(row, x int, k spanKind) string {
	bl := it.layout
	if bl == nil || row < 0 || row >= len(bl.ranges) {
		return ""
	}
	r := bl.ranges[row]
	col := bl.col
	for i, ch := range bl.text[r[0]:r[1]] {
		w := lipgloss.Width(string(ch))
		if x >= col && x < col+w {
			off := r[0] + i
			for _, sp := range bl.spans {
				if sp.kind == k && off >= sp.start && off < sp.end {
					return bl.text[sp.start:sp.end]
				}
			}
			return ""
		}
		col += w
	}
	return ""
}

// urlAt returns the URL drawn at screen (x, y), or "".
func (w window) urlAt(l layout, x, y int) string {
	r := y - l.mainY - w.pad
	if !l.inMain(y) || r < 0 || w.start+r >= w.end {
		return ""
	}
	idx := w.start + r
	it := w.owners[idx]
	if it == nil || it.kind != itemMsg {
		return ""
	}
	first := idx
	for first > 0 && w.owners[first-1] == it {
		first--
	}
	return it.spanAt(idx-first, x-l.tlX, spanURL)
}

// clickURL opens u in the browser (in the background, failures go to the
// current buffer).
func (m *Model) clickURL(u string) tea.Cmd {
	buf := m.current().name
	return func() tea.Msg {
		if err := openPath(u); err != nil {
			return lineMsg{buffer: buf, err: err}
		}
		return nil
	}
}
