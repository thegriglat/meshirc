package model

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A block (Body.Kind == KindBlock) is preformatted multi-line text: ASCII
// art, a stack trace, a table. Body.Text holds its lines joined with "\n";
// clients show them as they are (no word wrap, no markup), one timeline row
// per line. Limits apply on both ends: the sender refuses a block beyond
// them (CheckBlock), a receiver cuts it down (ClipBlock). Columns are
// counted in code points.
const (
	MaxBlockLines = 40
	MaxBlockCols  = 120
	BlockTabWidth = 8 // tabs expand to the next multiple of 8 columns
)

// NormalizeBlock splits s into block lines: CRLF and CR become LF, tabs are
// expanded to spaces (tab stops every BlockTabWidth columns), invalid UTF-8,
// control characters other than the line breaks and bidi overrides are
// removed, trailing spaces of every line are cut, and empty lines at the
// start and the end are dropped. A blank s yields no lines.
func NormalizeBlock(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	raw := strings.Split(s, "\n")
	lines := make([]string, 0, len(raw))
	for _, l := range raw {
		lines = append(lines, cleanBlockLine(l))
	}
	for len(lines) > 0 && lines[0] == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func cleanBlockLine(l string) string {
	var b strings.Builder
	col := 0
	for i := 0; i < len(l); {
		r, n := utf8.DecodeRuneInString(l[i:])
		i += n
		switch {
		case r == utf8.RuneError && n == 1:
		case r == '\t':
			pad := BlockTabWidth - col%BlockTabWidth
			b.WriteString(strings.Repeat(" ", pad))
			col += pad
		case unicode.IsControl(r), isBidiControl(r):
		default:
			b.WriteRune(r)
			col++
		}
	}
	return strings.TrimRight(b.String(), " ")
}

// isBidiControl reports the explicit directional formatting characters,
// which could make a line display differently from what it holds.
func isBidiControl(r rune) bool {
	return (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) || r == 0x200e || r == 0x200f || r == 0x061c
}

// CheckBlock normalizes s (NormalizeBlock) and checks the block limits. It
// returns the text to send: the normalized lines joined with "\n".
func CheckBlock(s string) (string, error) {
	lines := NormalizeBlock(s)
	if len(lines) == 0 {
		return "", fmt.Errorf("empty block")
	}
	if len(lines) > MaxBlockLines {
		return "", fmt.Errorf("block too long: %d lines (max %d)", len(lines), MaxBlockLines)
	}
	for i, l := range lines {
		if n := utf8.RuneCountInString(l); n > MaxBlockCols {
			return "", fmt.Errorf("block line %d is %d columns wide (max %d)", i+1, n, MaxBlockCols)
		}
	}
	return strings.Join(lines, "\n"), nil
}

// ClipBlock is the receiving side of CheckBlock: it normalizes s and cuts
// it to the limits instead of failing (MaxBlockLines lines, MaxBlockCols
// columns each). The result is "" for a blank block.
func ClipBlock(s string) string {
	lines := NormalizeBlock(s)
	if len(lines) > MaxBlockLines {
		lines = lines[:MaxBlockLines]
	}
	for i, l := range lines {
		if utf8.RuneCountInString(l) > MaxBlockCols {
			lines[i] = strings.TrimRight(string([]rune(l)[:MaxBlockCols]), " ")
		}
	}
	return strings.Join(lines, "\n")
}
