package tui

import (
	"strings"
	"time"
)

// The timeline of a buffer is its items rendered in order, plus rows that
// are not items: the "new messages" read marker, a day separator between
// items of different (local) days, and one summary row in place of a run of
// presence notices (presence.go). They are computed on every build, never
// stored, so history inserted at the top or a message sorted into the
// middle gets the right separators by construction.

// timeNow is the clock of day labels; tests replace it.
var timeNow = time.Now

// dayLabel names the local day of t: "Today", "Yesterday", "Thu, 10 Dec",
// with the year when it is not the current one.
func dayLabel(t time.Time) string {
	now := timeNow().Local()
	t = t.Local()
	ty, tm, td := t.Date()
	day := time.Date(ty, tm, td, 0, 0, 0, 0, time.Local)
	ny, nm, nd := now.Date()
	today := time.Date(ny, nm, nd, 0, 0, 0, 0, time.Local)
	switch {
	case day.Equal(today):
		return "Today"
	case day.Equal(today.AddDate(0, 0, -1)):
		return "Yesterday"
	case ty == ny:
		return t.Format("Mon, 2 Jan")
	}
	return t.Format("Mon, 2 Jan 2006")
}

// dayKey identifies the local calendar day of t.
func dayKey(t time.Time) int {
	y, m, d := t.Local().Date()
	return y*10000 + int(m)*100 + d
}

// daySepLine is "── label ─────" spanning width w.
func daySepLine(label string, w int) string {
	s := "── " + label + " "
	if len(s)+2 > w {
		return styleDim.Render(truncate(strings.Repeat("─", 2)+" "+label, w))
	}
	return styleDim.Render(s + strings.Repeat("─", w-len(s)))
}

// timelineRows renders b at width w: the lines and, for each, the item it
// belongs to (nil for separator rows; a presence summary belongs to the
// first notice of its run).
func (m *Model) timelineRows(b *buffer, w int) ([]string, []*item) {
	mark := m.marks[b]
	var out []string
	var owners []*item
	add := func(it *item, lines []string) {
		for _, l := range lines {
			out = append(out, l)
			owners = append(owners, it)
		}
	}
	prevDay := 0
	for i := 0; i < len(b.items); i++ {
		it := b.items[i]
		if !it.ts.IsZero() {
			if d := dayKey(it.ts); prevDay != 0 && d != prevDay {
				add(nil, []string{daySepLine(dayLabel(it.ts), w)})
			}
			prevDay = dayKey(it.ts)
		}
		last := it
		if it.isBlock() {
			it.syncBlock(m.artMode)
		}
		if n := presenceRun(b.items[i:], mark); n > 1 {
			last = b.items[i+n-1]
			add(it, presenceItem(b.items[i:i+n]).render(w, m.nick))
			i += n - 1
			if !last.ts.IsZero() {
				prevDay = dayKey(last.ts)
			}
		} else {
			if it.kind == itemMsg && it.msg.Reply != "" {
				add(nil, []string{b.quoteRow(it, w)})
			}
			add(it, it.render(w, m.nick))
		}
		if last == mark && i < len(b.items)-1 {
			add(nil, []string{dividerLine(w)})
		}
	}
	return out, owners
}

// rowDelta is how many timeline rows it adds to b (already inserted): its
// own lines and any separator or summary it changes.
func (m *Model) rowDelta(b *buffer, it *item) int {
	w := m.timelineWidth()
	with, _ := m.timelineRows(b, w)
	idx := -1
	for i, o := range b.items {
		if o == it {
			idx = i
			break
		}
	}
	if idx < 0 {
		return 0
	}
	saved := b.items
	b.items = append(append([]*item(nil), saved[:idx]...), saved[idx+1:]...)
	without, _ := m.timelineRows(b, w)
	b.items = saved
	return len(with) - len(without)
}
