package tui

import (
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/thegriglat/meshirc/internal/invite"
)

// Channel mentions ("#asdev") in message text are drawn as links; clicking
// one focuses that channel, or puts "/join #name" into the input when it is
// not joined (Enter joins it as a public channel; a secret can be added).

// chanTrail is punctuation dropped from the end of a mention ("see #dev.").
const chanTrail = ".,;:!?)]}>\"'"

// chanSpans returns the byte ranges [start, end) of channel mentions in s.
// A mention starts with '#' at the start of s or after a space or an
// opening bracket/quote, and runs to the next space or comma.
func chanSpans(s string) [][2]int {
	var out [][2]int
	for i := 0; i < len(s); i++ {
		if s[i] != '#' {
			continue
		}
		if i > 0 && !strings.ContainsRune(" \t([{<\"'", rune(s[i-1])) {
			continue
		}
		j := i + 1
		for j < len(s) && s[j] != ',' && !unicode.IsSpace(rune(s[j])) {
			j++
		}
		k := j
		for k > i+1 && strings.IndexByte(chanTrail, s[k-1]) >= 0 {
			k--
		}
		if k > i+1 && invite.ValidChannel(s[i:k]) == nil {
			out = append(out, [2]int{i, k})
		}
		i = j - 1
	}
	return out
}

// renderChans renders a wrapped body line with st, channel mentions in
// styleChan.
func renderChans(l string, st lipgloss.Style) string {
	spans := chanSpans(l)
	if len(spans) == 0 {
		return st.Render(l)
	}
	var b strings.Builder
	prev := 0
	for _, sp := range spans {
		if sp[0] > prev {
			b.WriteString(st.Render(l[prev:sp[0]]))
		}
		b.WriteString(styleChan.Render(l[sp[0]:sp[1]]))
		prev = sp[1]
	}
	if prev < len(l) {
		b.WriteString(st.Render(l[prev:]))
	}
	return b.String()
}

// chanAt returns the channel mention under screen column x of a rendered
// timeline row (x relative to the row start), or "".
func chanAt(row string, x int) string {
	plain := stripANSI(row)
	col := 0
	for i, r := range plain {
		w := lipgloss.Width(string(r))
		if x >= col && x < col+w {
			for _, sp := range chanSpans(plain) {
				if i >= sp[0] && i < sp[1] {
					return strings.ToLower(plain[sp[0]:sp[1]])
				}
			}
			return ""
		}
		col += w
	}
	return ""
}

// clickChan focuses a mentioned channel, or offers to join it.
func (m *Model) clickChan(name string) tea.Cmd {
	if _, b := m.find(name); b != nil {
		m.focusName(name)
		return nil
	}
	m.input.SetValue("/join " + name)
	m.input.CursorEnd()
	return nil
}
