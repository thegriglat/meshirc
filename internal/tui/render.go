package tui

import (
	"net/url"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/thegriglat/meshirc/internal/invite"
	"github.com/thegriglat/meshirc/internal/model"
)

const (
	nickCol     = 14 // nick column width when the pane is wide enough
	alignMinW   = 50 // pane width from which the nick column is aligned
	minBodyW    = 12 // below this body width the prefix wraps with the body
	tsLayout    = "15:04"
	colSep      = "│"
	markNotice  = "--"
	markError   = "!!"
	markXfer    = "<>"
	markAction  = "*"
	dividerText = " new messages "
	// bodyCol is the body column of an aligned row: "15:04 " + nick
	// column + " │ ".
	bodyCol = len(tsLayout) + 1 + nickCol + 3
)

// nickCell renders an author for the nick column: the nick in its colour
// (bold for own messages) and the "·abcd" peer suffix dimmed. max > 0 caps
// the width.
func nickCell(nick, authorID string, mine bool, max int) (string, int) {
	full := displayNick(nick, authorID)
	if max > 0 && lipgloss.Width(full) > max {
		full = truncate(full, max)
	}
	name, suffix := full, ""
	if i := strings.LastIndex(full, "·"); i > 0 {
		name, suffix = full[:i], full[i:]
	}
	ns := lipgloss.NewStyle().Foreground(nickColor(authorID, nick))
	if mine {
		ns = ns.Bold(true)
	}
	out := ns.Render(name)
	if suffix != "" {
		out += styleDim.Render(suffix)
	}
	return out, lipgloss.Width(full)
}

// render returns the wrapped, styled lines of it for width w. Every line but
// links is "time  nick-column │ body", the body wrapped with a hanging
// indent.
func (it *item) render(w int, ownNick string) []string {
	if w < 1 {
		w = 1
	}
	if it.cache != nil && it.cacheW == w && it.cacheNick == ownNick && (it.file == nil || it.cacheVer == it.file.ver) {
		return it.cache
	}
	if it.kind == itemLink {
		it.cache, it.cacheW, it.cacheNick = renderLink(it.text, w), w, ownNick
		return it.cache
	}
	if it.isBlock() {
		it.cache, it.cacheW, it.cacheNick, it.layout = it.renderBlock(w), w, ownNick, nil
		return it.cache
	}
	aligned := w >= alignMinW
	maxNick := 0
	if aligned {
		maxNick = nickCol
	}

	var col string // styled nick-column content
	colW := 0
	var body string
	bodyStyle := styleText
	links := false // body may hold #channel mentions

	switch it.kind {
	case itemMsg:
		m := it.msg
		switch m.Kind {
		case model.KindAction:
			col, colW = styleAction.Render(markAction), len(markAction)
			body = displayNick(m.Nick, m.Author) + " " + sanitize(m.Text)
			bodyStyle, links = styleAction, true
		case model.KindTopic:
			col, colW, body, bodyStyle = topicLine(m)
		default:
			col, colW = nickCell(m.Nick, m.Author, m.Mine, maxNick)
			switch m.Kind {
			case model.KindFile:
				body, bodyStyle = fileBody(it.file, m.File)
			case model.KindInvite:
				body, bodyStyle = inviteBody(m, it.accepted)
			case model.KindSystem, model.KindRekey:
				body = sanitize(m.Text)
				bodyStyle = styleDim.Italic(true)
			case model.KindDeleted:
				body, bodyStyle = deletedText, styleDim.Italic(true)
			default:
				body, links = sanitize(m.Text), true
			}
		}
	case itemNotice:
		col, colW = styleDim.Render(markNotice), len(markNotice)
		body, bodyStyle = it.text, styleDim
		if it.file != nil { // a /files row: follows the file's state
			body, bodyStyle = it.fileRowText(), styleFile
			if it.file.deleted {
				bodyStyle = styleDim
			}
		}
	case itemError:
		col, colW = styleErr.Bold(true).Render(markError), len(markError)
		body, bodyStyle = it.text, styleErr
	case itemTransfer:
		col, colW = styleFile.Render(markXfer), len(markXfer)
		body, bodyStyle = it.text, styleFile
	}
	if it.highlight {
		bodyStyle = styleHighlight
	}

	pad := ""
	if aligned && colW < nickCol {
		pad = strings.Repeat(" ", nickCol-colW)
	}
	ts := it.ts.Local().Format(tsLayout)
	prefix := styleDim.Render(ts) + " " + pad + col + " " + styleSep.Render(colSep) + " "

	pw := lipgloss.Width(prefix)
	bl := &bodyLayout{text: body, col: pw}
	if links {
		bl.spans = bodySpans(body, ownNick)
	}
	if w-pw < minBodyW {
		// too narrow for a hanging indent: wrap the prefix together with
		// the body, unstyled prefix to keep wrapping exact.
		pp := stripANSI(prefix)
		bl.text, bl.col = pp+body, 0
		for i := range bl.spans {
			bl.spans[i].start += len(pp)
			bl.spans[i].end += len(pp)
		}
	}
	bl.ranges = wrapRanges(bl.text, w-bl.col)
	var lines []string
	for i, r := range bl.ranges {
		l := renderRange(bl.text, r, bl.spans, bodyStyle, it.highlight)
		switch {
		case bl.col == 0:
		case i == 0:
			l = prefix + l
		default:
			l = strings.Repeat(" ", pw-2) + styleSep.Render(colSep) + " " + l
		}
		lines = append(lines, l)
	}
	it.layout = bl
	lines = pendingMark(it, lines, w)
	it.cache, it.cacheW, it.cacheNick = lines, w, ownNick
	if it.file != nil {
		it.cacheVer = it.file.ver
	}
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

// fileBody is the body of a file message: the numbered line of its entry,
// styled by state.
func fileBody(e *fileEntry, f *model.FileRef) (string, lipgloss.Style) {
	if e == nil || f == nil {
		return "[file] (missing reference)", styleErr
	}
	st := styleFile
	switch e.state {
	case fileRemote:
		st = styleFile.Bold(true)
	case fileFailed:
		st = styleErr
	case fileDownloading:
		st = styleHighlight
	}
	return fileLine(e), st
}

// inviteChannel extracts the channel of an invite link. Links that do not
// pass invite.Parse (e.g. a malformed inviter ID) still yield the channel
// when the path is readable; ok is false for anything that is not a join
// link.
func inviteChannel(link string) (string, bool) {
	link = strings.TrimSpace(link)
	if inv, err := invite.Parse(link); err == nil {
		return inv.Channel, true
	}
	rest, ok := strings.CutPrefix(link, LinkScheme+"join/")
	if !ok {
		return "", false
	}
	name, _, _ := strings.Cut(rest, "?")
	name, err := url.PathUnescape(name)
	if err != nil || name == "" {
		return "", false
	}
	ch, err := NormalizeChannel(sanitize(name))
	return ch, err == nil
}

// inviteBody is the compact text of an invite message: the channel and how
// to accept it, never the (long, secret-bearing) link itself.
func inviteBody(m *model.Message, accepted bool) (string, lipgloss.Style) {
	ch, ok := inviteChannel(m.Text)
	switch {
	case !ok:
		return "sent an invite link that cannot be read", styleErr
	case m.Mine:
		return "invite to " + ch + " sent", styleDim
	case accepted:
		return "invited you to " + ch + " (accepted)", styleDim
	}
	return "invites you to " + ch + " - click or /accept", styleFile.Bold(true)
}

// dividerLine is the "new messages" read marker spanning width w.
func dividerLine(w int) string {
	if w < len(dividerText)+4 {
		return styleMarker.Render(strings.Repeat("-", w))
	}
	return styleMarker.Render("───" + dividerText + strings.Repeat("─", w-3-len(dividerText)))
}
