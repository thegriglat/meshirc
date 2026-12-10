package tui

import (
	"hash/fnv"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// Colours are adaptive (light/dark terminal background) ANSI-256 indexes, so
// they degrade gracefully and look the same on every terminal.
type ac = lipgloss.AdaptiveColor

var (
	colText      = ac{Light: "235", Dark: "252"}
	colDim       = ac{Light: "245", Dark: "244"}
	colFaint     = ac{Light: "251", Dark: "238"}
	colBarBg     = ac{Light: "254", Dark: "236"}
	colBarFg     = ac{Light: "238", Dark: "250"}
	colSelBg     = ac{Light: "253", Dark: "237"}
	colAccent    = ac{Light: "25", Dark: "75"}
	colHighlight = ac{Light: "166", Dark: "214"}
	colErr       = ac{Light: "160", Dark: "203"}
	colFile      = ac{Light: "30", Dark: "80"}
	colAction    = ac{Light: "97", Dark: "176"}
	colBadgeFg   = ac{Light: "231", Dark: "232"}
	colURL       = ac{Light: "26", Dark: "117"}
	colCode      = ac{Light: "88", Dark: "223"}
	colCodeBg    = ac{Light: "255", Dark: "235"}
)

var (
	styleText      = lipgloss.NewStyle().Foreground(colText)
	styleDim       = lipgloss.NewStyle().Foreground(colDim)
	styleSep       = lipgloss.NewStyle().Foreground(colFaint)
	styleErr       = lipgloss.NewStyle().Foreground(colErr)
	styleHighlight = lipgloss.NewStyle().Foreground(colHighlight).Bold(true)
	styleFile      = lipgloss.NewStyle().Foreground(colFile)
	styleAction    = lipgloss.NewStyle().Foreground(colAction).Italic(true)
	styleAccent    = lipgloss.NewStyle().Foreground(colAccent).Bold(true)
	styleMarker    = lipgloss.NewStyle().Foreground(colAccent)
	styleBar       = lipgloss.NewStyle().Background(colBarBg).Foreground(colBarFg)
	styleSel       = lipgloss.NewStyle().Background(colSelBg).Foreground(colText)
	styleBadge     = lipgloss.NewStyle().Background(colAccent).Foreground(colBadgeFg).Bold(true)
	styleChan      = lipgloss.NewStyle().Foreground(colHighlight).Underline(true)
	styleTagPub    = lipgloss.NewStyle().Foreground(colHighlight)
	styleBadgeHL   = lipgloss.NewStyle().Background(colHighlight).Foreground(colBadgeFg).Bold(true)
	styleURL       = lipgloss.NewStyle().Foreground(colURL).Underline(true)
	styleCode      = lipgloss.NewStyle().Foreground(colCode).Background(colCodeBg)

	// nickPalette pairs are picked by the same index on light and dark
	// backgrounds: saturated hues readable on both. No greys, browns or
	// olives (they read as dimmed text), and none of the role colours
	// (errors, highlight, accent, files).
	nickPalette = []ac{
		{Light: "161", Dark: "204"}, {Light: "55", Dark: "147"}, {Light: "64", Dark: "149"},
		{Light: "28", Dark: "114"}, {Light: "29", Dark: "79"}, {Light: "32", Dark: "81"},
		{Light: "20", Dark: "111"}, {Light: "61", Dark: "141"}, {Light: "91", Dark: "177"},
		{Light: "127", Dark: "212"},
	}
)

// nickColor returns the stable colour of an author: hashed from the peer ID
// (so a nick change keeps the colour and two people with the same nick
// differ), or from the nick when there is no ID.
func nickColor(authorID, nick string) ac {
	key := authorID
	if key == "" {
		key = strings.ToLower(nick)
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	return nickPalette[h.Sum32()%uint32(len(nickPalette))]
}

// seg is a styled piece of a bar.
type seg struct {
	s  string
	st lipgloss.Style
}

// renderBar lays out left- and right-aligned segments on one row of exactly
// w cells, every segment drawn over base (so backgrounds stay continuous).
// When both sides do not fit, the right side is dropped and the left side is
// truncated.
func renderBar(w int, base lipgloss.Style, left, right []seg) string {
	if w <= 0 {
		return ""
	}
	width := func(ss []seg) int {
		n := 0
		for _, s := range ss {
			n += lipgloss.Width(s.s)
		}
		return n
	}
	rw := width(right)
	if width(left)+rw > w {
		right, rw = nil, 0
	}
	var sb strings.Builder
	used := 0
	for _, s := range left {
		room := w - rw - used
		if room <= 0 {
			break
		}
		t := s.s
		if lipgloss.Width(t) > room {
			t = truncate(t, room)
		}
		sb.WriteString(s.st.Inherit(base).Render(t))
		used += lipgloss.Width(t)
	}
	if fill := w - rw - used; fill > 0 {
		sb.WriteString(base.Render(strings.Repeat(" ", fill)))
	}
	for _, s := range right {
		sb.WriteString(s.st.Inherit(base).Render(s.s))
	}
	return sb.String()
}
