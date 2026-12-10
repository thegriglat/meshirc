package tui

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/thegriglat/meshirc/internal/model"
)

// fixNow pins the clock of day labels.
func fixNow(t *testing.T, now time.Time) {
	old := timeNow
	timeNow = func() time.Time { return now }
	t.Cleanup(func() { timeNow = old })
}

// rowIndex returns the index of the first line of lines containing s, or -1.
func rowIndex(lines []string, s string) int {
	for i, l := range lines {
		if strings.Contains(l, s) {
			return i
		}
	}
	return -1
}

func TestDayLabel(t *testing.T) {
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.Local)
	fixNow(t, now)
	cases := map[time.Time]string{
		now.Add(-8 * time.Hour):  "Today",
		now.AddDate(0, 0, -1):    "Yesterday",
		now.AddDate(0, 0, -3):    "Mon, 7 Dec",
		now.AddDate(-1, 0, 0):    "Wed, 10 Dec 2025",
		now.Add(-10 * time.Hour): "Yesterday",
	}
	for ts, want := range cases {
		if got := dayLabel(ts); got != want {
			t.Errorf("%v: %q, want %q", ts, got, want)
		}
	}
	for _, w := range []int{1, 5, 12, 40} {
		if lw := lipgloss.Width(daySepLine("Wed, 10 Dec 2025", w)); lw > w {
			t.Errorf("width %d: separator is %d wide", w, lw)
		}
	}
}

func TestDaySeparators(t *testing.T) {
	now := time.Now()
	fixNow(t, now)
	m, fb := newTestModel(t)
	old := now.AddDate(0, 0, -3)
	for i := 0; i < 5; i++ {
		fb.AddMessage(model.Message{Buffer: "#demo", Author: FakeBobID, Nick: "bob", TS: old.Add(time.Duration(i) * time.Second), Text: fmt.Sprintf("old %d", i)})
	}
	y := now.AddDate(0, 0, -1)
	for i := 0; i < historyPage; i++ {
		fb.AddMessage(model.Message{Buffer: "#demo", Author: FakeAliceID, Nick: "alice", TS: y.Add(time.Duration(i) * time.Second), Text: fmt.Sprintf("y %d", i)})
	}
	fb.SetupDemo(0)
	pump(m, fb)
	m.focusName("#demo")
	b := m.current()
	fb.Inject(model.Message{Buffer: "#demo", Author: FakeAliceID, Nick: "alice", TS: now, Text: "fresh"})
	pump(m, fb)

	lines := strings.Split(bufText(m, b), "\n")
	if strings.Count(bufText(m, b), "── Yesterday") != 0 {
		t.Fatalf("separator above the first item:\n%s", bufText(m, b))
	}
	today := rowIndex(lines, "── Today ─")
	if today < 0 || today > rowIndex(lines, "fresh") || today < rowIndex(lines, fmt.Sprintf("y %d", historyPage-1)) {
		t.Fatalf("Today separator at %d:\n%s", today, bufText(m, b))
	}

	// older history lands at the top: a separator between it and yesterday
	m.focusName("#demo")
	for i := 0; i < 200 && !b.noMoreHistory; i++ {
		send(m, key(tea.KeyPgUp))
	}
	txt := bufText(m, b)
	lines = strings.Split(txt, "\n")
	ys := rowIndex(lines, "── Yesterday ─")
	if ys < 0 || ys < rowIndex(lines, "old 4") || ys > rowIndex(lines, "y 0") {
		t.Fatalf("Yesterday separator at %d:\n%s", ys, txt)
	}
	if strings.Count(txt, "── Yesterday") != 1 || strings.Count(txt, "── Today") != 1 {
		t.Fatalf("separators repeated:\n%s", txt)
	}
	if strings.Count(txt, "── ") != 2 {
		t.Fatalf("unexpected separators:\n%s", txt)
	}
}

// TestDaySeparatorScroll: a message of a new day arriving while scrolled up
// keeps the view still, separator included.
func TestDaySeparatorScroll(t *testing.T) {
	now := time.Now()
	fixNow(t, now)
	m, fb := setupDemo(t, 0)
	m.focusName("#demo")
	for i := 0; i < 60; i++ {
		fb.Inject(model.Message{Buffer: "#demo", Author: FakeAliceID, Nick: "alice", TS: now.AddDate(0, 0, -1).Add(time.Duration(i) * time.Second), Text: "line " + strconv.Itoa(i)})
	}
	pump(m, fb)
	send(m, key(tea.KeyPgUp))
	before := plainRows(m)
	fb.Inject(model.Message{Buffer: "#demo", Author: FakeBobID, Nick: "bob", TS: now.Add(time.Hour), Text: "tomorrow-ish"})
	pump(m, fb)
	after := plainRows(m)
	l := m.layout()
	for y := l.mainY; y < l.mainY+l.mainH-1; y++ { // the last row carries the "new below" badge
		if before[y] != after[y] {
			t.Fatalf("row %d moved:\n%q\n%q", y, before[y], after[y])
		}
	}
}

func TestURLSpans(t *testing.T) {
	cases := map[string][]string{
		"see https://example.com/a.":                 {"https://example.com/a"},
		"(see http://x.org/wiki/Foo_(bar)) ok":       {"http://x.org/wiki/Foo_(bar)"},
		"(http://x.org/a)":                           {"http://x.org/a"},
		"<https://x.org/?q=1&b=2>, and HTTPS://Y.io": {"https://x.org/?q=1&b=2", "HTTPS://Y.io"},
		"fohttp://x.org http:// https://a https:":    {"https://a"},
		"\"http://q.com/x\"!":                        {"http://q.com/x"},
		"[http://a.b/c]; http://d.e/f?":              {"http://a.b/c", "http://d.e/f"},
		"no urls here, ftp://x.org":                  nil,
	}
	for in, want := range cases {
		var got []string
		for _, sp := range urlSpans(in) {
			got = append(got, in[sp[0]:sp[1]])
		}
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestBodySpans(t *testing.T) {
	s := "me: run `go test http://x.org me` then see http://y.org/#me #dev, Me!"
	var got []string
	for _, sp := range bodySpans(s, "me") {
		got = append(got, fmt.Sprintf("%d:%s", sp.kind, s[sp.start:sp.end]))
	}
	want := []string{
		fmt.Sprintf("%d:me", spanNick),
		fmt.Sprintf("%d:`", spanTick), fmt.Sprintf("%d:go test http://x.org me", spanCode), fmt.Sprintf("%d:`", spanTick),
		fmt.Sprintf("%d:http://y.org/#me", spanURL),
		fmt.Sprintf("%d:#dev", spanChan),
		fmt.Sprintf("%d:Me", spanNick),
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
	if sp := codeSpans("a `` b `c"); len(sp) != 0 {
		t.Fatalf("unpaired/empty backticks: %v", sp)
	}
	if sp := nickSpans("meme me-too some me", "me"); len(sp) != 1 || sp[0][0] != 17 {
		t.Fatalf("nick spans %v", sp)
	}
}

func TestWrapRanges(t *testing.T) {
	cases := []struct {
		s    string
		w    int
		want []string
	}{
		{"hello world foo", 11, []string{"hello world", "foo"}},
		{"hello   world", 7, []string{"hello", "world"}},
		{"aaaaaaaaaa bb", 4, []string{"aaaa", "aaaa", "aa", "bb"}},
		{"ab http://x.org/q", 12, []string{"ab", "http://x.org", "/q"}},
		{"кот пёс", 3, []string{"кот", "пёс"}},
		{"", 5, []string{""}},
	}
	for _, c := range cases {
		var got []string
		for _, r := range wrapRanges(c.s, c.w) {
			got = append(got, c.s[r[0]:r[1]])
		}
		if strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("%q/%d: %q, want %q", c.s, c.w, got, c.want)
		}
		for _, l := range got {
			if lipgloss.Width(l) > c.w {
				t.Errorf("%q/%d: line %q too wide", c.s, c.w, l)
			}
		}
	}
	// a URL that fits is not broken
	s := "look " + strings.Repeat("x", 10) + " https://example.com/path"
	for _, r := range wrapRanges(s, 26) {
		if l := s[r[0]:r[1]]; strings.Contains(l, "https") && l != "https://example.com/path" {
			t.Fatalf("URL broken: %q", l)
		}
	}
}

func TestClickWrappedURL(t *testing.T) {
	opened := stubOpen(t, nil)
	m, fb := setupDemo(t, 0)
	m.focusName("#demo")
	u := "https://example.com/" + strings.Repeat("abcdefghij", 15) + "/end"
	fb.Inject(model.Message{Buffer: "#demo", Author: FakeAliceID, Nick: "alice", Text: "look (" + u + ")."})
	pump(m, fb)

	// every row of the URL opens all of it; the text around it does not
	x, y := chanRow(t, m, "https://example")
	send(m, click(x+3, y))
	x2, y2 := chanRow(t, m, "/end")
	if y2 <= y+1 {
		t.Fatalf("URL not wrapped over 3+ rows: %d..%d", y, y2)
	}
	send(m, click(x2+1, y2))
	send(m, click(m.layout().tlX+30, y+1)) // a middle row
	send(m, click(x2+5, y2))               // the ")." after it
	send(m, click(x-2, y))                 // "(" before it
	got := opened()
	if len(got) != 3 {
		t.Fatalf("opened %q", got)
	}
	for _, g := range got {
		if g != u {
			t.Fatalf("opened %q, want %q", g, u)
		}
	}
}

// withANSI renders with colours so styles can be checked.
func withANSI(t *testing.T) {
	old := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(old) })
}

func TestMarkupRender(t *testing.T) {
	withANSI(t)
	m, fb := setupDemo(t, 0)
	m.focusName("#demo")
	fb.Inject(model.Message{Buffer: "#demo", Author: FakeAliceID, Nick: "alice", Text: "hi me, try `make` at https://x.org"})
	pump(m, fb)
	b := m.current()
	it := b.items[len(b.items)-1]
	row := strings.Join(it.render(80, "me"), "\n")
	plain := stripANSI(row)
	if !strings.Contains(plain, "hi me, try `make` at https://x.org") {
		t.Fatalf("text changed: %q", plain)
	}
	for _, want := range []string{
		spanStyle(spanNick, styleHighlight, true).Render("me"),
		styleCode.Render("make"),
		styleDim.Render("`"),
		styleURL.Render("https://x.org"),
	} {
		if !strings.Contains(row, want) {
			t.Errorf("missing %q in %q", want, row)
		}
	}
	// own nick in an ordinary (own) line: bold
	mine := &item{kind: itemMsg, ts: time.Now(), msg: &model.Message{Nick: "me", Mine: true, Kind: model.KindText, Text: "I am me"}}
	if r := strings.Join(mine.render(80, "me"), ""); !strings.Contains(r, styleText.Bold(true).Render("me")) {
		t.Errorf("own nick not bold: %q", r)
	}
}

func TestParsePresence(t *testing.T) {
	cases := map[string]string{
		"alice joined":                  "alice joined",
		"alice has joined #dev":         "alice joined",
		"bob left":                      "bob left",
		"bob quit":                      "bob left",
		"joined #demo":                  "you joined",
		"carol is now known as dave":    "carol renamed dave",
		"you are now known as zed":      "you renamed zed",
		"alice joined the fun":          "",
		"fake backend: no network":      "",
		"beginning of history":          "",
		"[#x] alice joined #x and more": "",
	}
	for in, want := range cases {
		p, ok := parsePresence(in)
		got := ""
		if ok {
			got = strings.TrimSpace(p.who + " " + p.verb + " " + p.to)
		}
		if got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestPresenceCollapse(t *testing.T) {
	m, fb := setupDemo(t, 0)
	m.focusName("#demo")
	m.mem.hidden = true // full-width timeline: lines are matched unwrapped
	for _, s := range []string{"alice joined", "bob joined", "carol left", "alice joined", "dave is now known as dan"} {
		m.addLine("#demo", itemNotice, s)
	}
	fb.Inject(model.Message{Buffer: "#demo", Author: FakeAliceID, Nick: "alice", Text: "hello"})
	pump(m, fb)
	m.addLine("#demo", itemNotice, "erin joined")
	m.addLine("#demo", itemNotice, "beginning of history")
	m.addLine("#demo", itemNotice, "frank left")
	m.addLine("#demo", itemNotice, "gina left")

	txt := bufText(m, m.current())
	for _, want := range []string{
		// "joined #demo" from SetupDemo starts the run
		"-- │ you, alice, bob joined; carol left; dave is now dan\n",
		"-- │ erin joined\n",
		"-- │ beginning of history\n",
		"-- │ frank, gina left\n",
	} {
		if !strings.Contains(txt, want) {
			t.Errorf("missing %q in\n%s", want, txt)
		}
	}
	if strings.Contains(txt, "carol left\n") {
		t.Errorf("not collapsed:\n%s", txt)
	}
}

// TestPresenceMarkBreaksRun: the "new messages" divider is not swallowed
// by a summary.
func TestPresenceMarkBreaksRun(t *testing.T) {
	m, _ := setupDemo(t, 0)
	m.focusName("#demo")
	m.addLine("#demo", itemNotice, "alice joined")
	m.focusName("#random")
	m.addLine("#demo", itemNotice, "bob joined")
	m.addLine("#demo", itemNotice, "carol joined")
	m.focusName("#demo")
	txt := bufText(m, m.current())
	if !strings.Contains(txt, "you, alice joined\n───"+dividerText) || !strings.Contains(txt, "bob, carol joined") {
		t.Fatalf("divider and runs:\n%s", txt)
	}
}

func TestViewSizesMarkup(t *testing.T) {
	now := time.Now()
	fixNow(t, now)
	m, fb := setupDemo(t, 0)
	m.focusName("#demo")
	for i := 0; i < 5; i++ {
		fb.Inject(model.Message{Buffer: "#demo", Author: FakeBobID, Nick: "bob", TS: now.AddDate(0, 0, i-5),
			Text: "me see https://example.com/" + strings.Repeat("long-path-", i*5) + " and `code with spaces` #random"})
		m.addLine("#demo", itemNotice, fmt.Sprintf("p%d joined", i))
		m.addLine("#demo", itemNotice, fmt.Sprintf("q%d left", i))
	}
	pump(m, fb)
	for _, sz := range [][2]int{{1, 1}, {5, 2}, {10, 3}, {20, 5}, {39, 4}, {41, 6}, {60, 8}, {80, 24}, {100, 30}, {300, 80}} {
		send(m, tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		checkView(t, m, sz[0], sz[1])
		send(m, key(tea.KeyPgUp))
		checkView(t, m, sz[0], sz[1])
	}
}

// xterm256 returns the RGB of an xterm-256 colour index.
func xterm256(n int) (r, g, b int) {
	switch {
	case n < 16:
		base := [][3]int{{0, 0, 0}, {128, 0, 0}, {0, 128, 0}, {128, 128, 0}, {0, 0, 128}, {128, 0, 128}, {0, 128, 128}, {192, 192, 192},
			{128, 128, 128}, {255, 0, 0}, {0, 255, 0}, {255, 255, 0}, {0, 0, 255}, {255, 0, 255}, {0, 255, 255}, {255, 255, 255}}
		return base[n][0], base[n][1], base[n][2]
	case n < 232:
		lv := []int{0, 95, 135, 175, 215, 255}
		n -= 16
		return lv[n/36], lv[n/6%6], lv[n%6]
	}
	v := 8 + 10*(n-232)
	return v, v, v
}

// TestNickPalette: nick colours are saturated (no greys, browns that read
// as dimmed text), distinct from the role colours, light enough on dark
// and dark enough on light backgrounds.
func TestNickPalette(t *testing.T) {
	if len(nickPalette) < 8 {
		t.Fatalf("only %d nick colours", len(nickPalette))
	}
	roles := []ac{colText, colDim, colFaint, colErr, colHighlight, colAccent, colFile}
	lum := func(r, g, b int) float64 { return 0.299*float64(r) + 0.587*float64(g) + 0.114*float64(b) }
	seen := map[ac]bool{}
	for _, c := range nickPalette {
		if seen[c] {
			t.Errorf("%v twice", c)
		}
		seen[c] = true
		for _, r := range roles {
			if c.Light == r.Light || c.Dark == r.Dark {
				t.Errorf("%v shares a role colour %v", c, r)
			}
		}
		for _, side := range []string{c.Light, c.Dark} {
			n, err := strconv.Atoi(side)
			if err != nil || n < 16 || n > 231 {
				t.Fatalf("%v: not a colour-cube index", c)
			}
			r, g, b := xterm256(n)
			if max(r, g, b)-min(r, g, b) < 80 {
				t.Errorf("%v: %s is greyish", c, side)
			}
			l := lum(r, g, b)
			if side == c.Dark && l < 110 {
				t.Errorf("%v: dark-theme colour %s too dark (%.0f)", c, side, l)
			}
			if side == c.Light && l > 150 {
				t.Errorf("%v: light-theme colour %s too light (%.0f)", c, side, l)
			}
		}
	}
}
