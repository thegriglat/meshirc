package tui

import (
	"strings"
	"testing"

	"github.com/thegriglat/meshirc/internal/model"
)

func TestChanSpans(t *testing.T) {
	cases := map[string][]string{
		"see #asdev":          {"#asdev"},
		"#a, #b. (#c) \"#d\"": {"#a", "#b", "#c", "#d"},
		"go to #dev!":         {"#dev"},
		"a#b x# #":            nil,
		"issue #12 and #кот":  {"#12", "#кот"},
		"http://x/#frag #ok?": {"#ok"},
		"#dev/#ops":           {"#dev/#ops"},
	}
	for in, want := range cases {
		var got []string
		for _, sp := range chanSpans(in) {
			got = append(got, in[sp[0]:sp[1]])
		}
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestChanAt(t *testing.T) {
	row := "\x1b[2m12:00\x1b[0m bob │ кот see #AsDev."
	i := strings.Index(stripANSI(row), "#AsDev")
	x := len([]rune(stripANSI(row)[:i]))
	for _, dx := range []int{0, 3, 5} {
		if got := chanAt(row, x+dx); got != "#asdev" {
			t.Errorf("x+%d: %q", dx, got)
		}
	}
	if got := chanAt(row, x+6); got != "" { // the trailing '.'
		t.Errorf("on dot: %q", got)
	}
	if got := chanAt(row, x-1); got != "" {
		t.Errorf("before: %q", got)
	}
}

// chanRow finds the screen row and column of text in the timeline.
func chanRow(t *testing.T, m *Model, text string) (x, y int) {
	t.Helper()
	for y, r := range plainRows(m) {
		if i := strings.Index(r, text); i >= 0 {
			return len([]rune(r[:i])), y
		}
	}
	t.Fatalf("%q not on screen:\n%s", text, strings.Join(plainRows(m), "\n"))
	return 0, 0
}

func TestClickChannelMention(t *testing.T) {
	m, fb := setupDemo(t, 0)
	m.focusName("#demo")
	fb.Inject(model.Message{Buffer: "#demo", Author: FakeAliceID, Nick: "alice", Text: "come to #random or #nowhere"})
	pump(m, fb)

	x, y := chanRow(t, m, "#random or")
	send(m, click(x+2, y))
	if m.current().name != "#random" {
		t.Fatalf("click on joined channel: current %q", m.current().name)
	}

	m.focusName("#demo")
	x, y = chanRow(t, m, "#nowhere")
	send(m, click(x+1, y))
	if m.current().name != "#demo" || m.input.Value() != "/join #nowhere" {
		t.Fatalf("click on unknown channel: current %q, input %q", m.current().name, m.input.Value())
	}
}
