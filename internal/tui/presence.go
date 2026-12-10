package tui

import (
	"strings"
)

// Presence notices ("alice joined", "bob left #dev", "carol is now known as
// dave", "joined #dev") are noise when they come in runs: consecutive ones
// are drawn as one dim summary row, "alice, bob joined; carol left".

// presence is a parsed presence notice: who did verb ("joined", "left",
// "renamed"); to is the new nick of a rename.
type presence struct {
	who, verb, to string
}

var presenceVerbs = map[string]string{
	"joined": "joined", "left": "left", "quit": "left", "parted": "left",
}

// parsePresence recognises presence notices. A notice without a subject
// ("joined #dev") is about the user.
func parsePresence(text string) (presence, bool) {
	f := strings.Fields(text)
	if len(f) == 0 {
		return presence{}, false
	}
	// "<who> is now known as <nick>", "you are now known as <nick>"
	if len(f) == 6 && f[2] == "now" && f[3] == "known" && f[4] == "as" &&
		(f[1] == "is" || f[0] == "you" && f[1] == "are") {
		return presence{who: f[0], verb: "renamed", to: f[5]}, true
	}
	if v, ok := presenceVerbs[f[0]]; ok && len(f) <= 2 && (len(f) == 1 || strings.HasPrefix(f[1], "#")) {
		return presence{who: "you", verb: v}, true
	}
	if len(f) >= 2 && f[1] == "has" {
		f = append(f[:1], f[2:]...)
	}
	if len(f) < 2 || len(f) > 3 {
		return presence{}, false
	}
	v, ok := presenceVerbs[f[1]]
	if !ok || len(f) == 3 && !strings.HasPrefix(f[2], "#") {
		return presence{}, false
	}
	return presence{who: f[0], verb: v}, true
}

// presenceRun is the length of the run of presence notices at the start of
// items. A run ends after mark (the "new messages" divider follows it) and
// at a change of day.
func presenceRun(items []*item, mark *item) int {
	n := 0
	for _, it := range items {
		if it.kind != itemNotice {
			break
		}
		if _, ok := parsePresence(it.text); !ok {
			break
		}
		if n > 0 && dayKey(it.ts) != dayKey(items[0].ts) {
			break
		}
		n++
		if it == mark {
			break
		}
	}
	return n
}

// presenceSummary merges presence notices: "alice, bob joined; carol left;
// dave is now dan", verbs in order of first appearance.
func presenceSummary(run []*item) string {
	var order []string
	who := map[string][]string{}
	seen := map[string]bool{}
	for _, it := range run {
		p, _ := parsePresence(it.text)
		name := p.who
		if p.verb == "renamed" {
			name = p.who + " is now " + p.to
		}
		key := p.verb + "\x00" + name
		if seen[key] {
			continue
		}
		seen[key] = true
		if _, ok := who[p.verb]; !ok {
			order = append(order, p.verb)
		}
		who[p.verb] = append(who[p.verb], name)
	}
	parts := make([]string, 0, len(order))
	for _, v := range order {
		s := strings.Join(who[v], ", ")
		if v != "renamed" {
			s += " " + v
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, "; ")
}

// presenceItem is the summary item of run, cached on its first item while
// the summary text does not change.
func presenceItem(run []*item) *item {
	text := presenceSummary(run)
	first := run[0]
	if first.summary == nil || first.summary.text != text {
		first.summary = &item{kind: itemNotice, ts: run[len(run)-1].ts, text: text}
	}
	return first.summary
}
