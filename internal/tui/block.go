package tui

import (
	"context"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/thegriglat/meshirc/internal/model"
)

// Blocks (model.KindBlock) are drawn as they are: one timeline row per
// line under the nick column, no wrapping and no markup (URLs, `code`,
// #channels, emoticons are plain text). A line wider than the pane is cut
// with a dim ">" at the right edge. How much of a block shows depends on
// the art mode (/set art):
//
//	collapsed  (default) a block of more than blockFoldAt lines shows its
//	           first blockFoldShow lines and "[+N lines — click to expand]"
//	on         every block in full
//	off        one line "[block from bob, 12 lines — click to show]"
//
// A click on the marker row toggles the block.

const (
	blockFoldAt   = 8 // blocks longer than this fold in collapsed mode
	blockFoldShow = 6 // lines a folded block keeps
	blockCut      = ">"
)

// artMode says how blocks are shown.
type artMode int

const (
	artCollapsed artMode = iota // the zero value is the default
	artOn
	artOff
)

var artModeNames = map[artMode]string{artCollapsed: "collapsed", artOn: "on", artOff: "off"}

func (a artMode) String() string { return artModeNames[a] }

// setArtMode applies "/set art on|collapsed|off". Blocks the user toggled
// fall back to the new mode.
func (m *Model) setArtMode(value string) error {
	for mode, name := range artModeNames {
		if strings.EqualFold(value, name) {
			m.artMode = mode
			return nil
		}
	}
	return fmt.Errorf("art must be on, collapsed or off (now %s)", m.artMode)
}

// blockView is the display state of a block message.
type blockView struct {
	lines  []string
	mode   artMode // the mode the item was last rendered for
	open   bool    // toggled by a click: expanded (collapsed mode) or shown (off mode)
	toggle int     // row of the rendered lines that toggles the block; -1: none
}

func (it *item) isBlock() bool {
	return it != nil && it.kind == itemMsg && it.msg != nil && it.msg.Kind == model.KindBlock
}

// block returns the display state of a block item, made on first use. The
// text is clipped and cleaned again: it may come from an old cache or a
// fake backend, and it is drawn without sanitize.
func (it *item) block() *blockView {
	if it.blk == nil {
		bv := &blockView{toggle: -1}
		if t := model.ClipBlock(it.msg.Text); t != "" {
			bv.lines = strings.Split(t, "\n")
		}
		it.blk = bv
	}
	return it.blk
}

// syncBlock makes a block item follow the art mode.
func (it *item) syncBlock(mode artMode) {
	if bv := it.block(); bv.mode != mode {
		bv.mode, bv.open = mode, false
		it.cache = nil
	}
}

// foldable reports whether the block has a toggle in its mode.
func (bv *blockView) foldable() bool {
	switch bv.mode {
	case artOff:
		return true
	case artCollapsed:
		return len(bv.lines) > blockFoldAt
	}
	return false
}

// renderBlock renders a block item for width w (see the top of the file).
func (it *item) renderBlock(w int) []string {
	bv := it.block()
	m := it.msg
	maxNick := 0
	if w >= alignMinW {
		maxNick = nickCol
	}
	col, colW := nickCell(m.Nick, m.Author, m.Mine, maxNick)
	pad := ""
	if maxNick > 0 && colW < nickCol {
		pad = strings.Repeat(" ", nickCol-colW)
	}
	prefix := styleDim.Render(it.ts.Local().Format(tsLayout)) + " " + pad + col + " " + styleSep.Render(colSep) + " "
	pw := lipgloss.Width(prefix)
	bw := w - pw
	narrow := bw < minBodyW // the prefix gets a row of its own
	if narrow {
		bw = w
	}

	style := styleText
	if it.highlight {
		style = styleHighlight
	}
	n := len(bv.lines)
	var rows []string
	mark := func(s string) {
		bv.toggle = len(rows)
		rows = append(rows, styleDim.Render(truncate(s, bw)))
	}
	bv.toggle = -1
	switch {
	case n == 0:
		rows = append(rows, styleDim.Render(truncate("[empty block]", bw)))
	case bv.mode == artOff && !bv.open:
		mark(fmt.Sprintf("[block from %s, %s — click to show]", sanitize(m.Nick), nLines(n)))
	case bv.foldable() && !bv.open && bv.mode == artCollapsed:
		for _, l := range bv.lines[:blockFoldShow] {
			rows = append(rows, blockLine(l, bw, style))
		}
		mark(fmt.Sprintf("[+%s — click to expand]", nLines(n-blockFoldShow)))
	default:
		for _, l := range bv.lines {
			rows = append(rows, blockLine(l, bw, style))
		}
		if bv.foldable() {
			if bv.mode == artOff {
				mark("[click to hide]")
			} else {
				mark("[click to collapse]")
			}
		}
	}

	out := make([]string, 0, len(rows)+1)
	if narrow {
		out = append(out, lipgloss.NewStyle().MaxWidth(w).Render(prefix))
		out = append(out, rows...)
		if bv.toggle >= 0 {
			bv.toggle++
		}
		return out
	}
	indent := strings.Repeat(" ", pw-2) + styleSep.Render(colSep) + " "
	for i, r := range rows {
		if i == 0 {
			out = append(out, prefix+r)
		} else {
			out = append(out, indent+r)
		}
	}
	return out
}

// nLines is "1 line" / "12 lines".
func nLines(n int) string { return fmt.Sprintf("%d %s", n, plural(n, "line", "lines")) }

// blockLine renders one block line in w cells: as it is, or cut with a
// dim ">" in the last cell when it is wider.
func blockLine(l string, w int, style lipgloss.Style) string {
	if lipgloss.Width(l) <= w {
		return style.Render(l)
	}
	if w <= 1 {
		return styleDim.Render(blockCut[:max(w, 0)])
	}
	var b strings.Builder
	used := 0
	for _, r := range l {
		rw := lipgloss.Width(string(r))
		if used+rw > w-1 {
			break
		}
		b.WriteRune(r)
		used += rw
	}
	return style.Render(b.String()) + strings.Repeat(" ", w-1-used) + styleDim.Render(blockCut)
}

// clickBlock handles a click on row y of block item it: on its toggle row
// it folds or unfolds the block. Any click on a block is consumed (its
// text has no links).
func (m *Model) clickBlock(w window, l layout, y int, it *item) {
	r := w.start + y - l.mainY - w.pad
	first := r
	for first > 0 && w.owners[first-1] == it {
		first--
	}
	bv := it.block()
	if bv.toggle < 0 || r-first != bv.toggle {
		return
	}
	b := m.current()
	before := len(it.cache)
	bv.open = !bv.open
	it.cache = nil
	// Scrolled up: keep the rows above in place, the block grows or
	// shrinks downwards. At the bottom it stays at the bottom.
	if b.scroll > 0 {
		b.scroll = max(b.scroll+len(it.render(m.timelineWidth(), m.nick))-before, 0)
	}
}

// --- multi-line paste ---

// pasteBlock is a bracketed paste of several lines into a channel or DM:
// rather than gluing the lines together in the input, ask whether to send
// them as a block. It reports whether it asked.
func (m *Model) pasteBlock(k tea.KeyMsg) bool {
	text := string(k.Runes)
	if !strings.ContainsAny(strings.TrimRight(text, "\r\n"), "\r\n") {
		return false
	}
	b := m.current()
	if !b.isChannel() && !b.isDM() {
		return false
	}
	block, err := model.CheckBlock(text)
	if err != nil {
		m.addLine(b.name, itemError, "cannot send the paste as a block: "+err.Error()+"; pasted as one line")
		return false
	}
	n := strings.Count(block, "\n") + 1
	if n < 2 {
		return false // only blank lines around one line of text
	}
	m.ask = &shareAsk{buffer: b.name, block: block, paste: k,
		prompt: fmt.Sprintf("send %d lines as a block? Enter - yes, Esc - no", n)}
	return true
}

// answerBlock handles Enter (send the block) or Esc (paste it into the
// input as one line, as without the question).
func (m *Model) answerBlock(a *shareAsk, yes bool) tea.Cmd {
	if !yes {
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(a.paste)
		return cmd
	}
	return m.sendBlock(a.buffer, a.block)
}

// sendBlock sends text as a block to buffer.
func (m *Model) sendBlock(buffer, text string) tea.Cmd {
	be := m.b
	m.current().scroll = 0
	return m.do(buffer, func(ctx context.Context) (tea.Msg, error) {
		return nil, be.Send(ctx, buffer, model.KindBlock, text)
	})
}
