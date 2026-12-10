package tui

import (
	"fmt"
	"strings"
)

// The command table is the one source of the command names (ParseCommand
// accepts nothing else), the /help text and the command popup with its
// syntax hints (cmdpopup.go).

// cmdForm is one way to call a command: its arguments and what it does.
type cmdForm struct {
	args string // "#chan [secret]"; "" = no arguments
	desc string
}

// argKind says what Tab completes in a command's first argument when the
// word does not start with '#' (a '#word' always completes channels).
type argKind int

const (
	argOther argKind = iota
	argChan          // a channel: "ra" completes to "#random"
	argArt           // an art name (artcmd.go)
)

// cmdSpec describes a command.
type cmdSpec struct {
	name    string
	aliases []string
	forms   []cmdForm // forms[0] is shown in the popup
	bare    bool      // runs without arguments: Enter on the exact name executes it
	arg     argKind
}

var commands = []cmdSpec{
	{name: "join", aliases: []string{"j"}, arg: argChan, forms: []cmdForm{
		{"#chan [secret]", "join a public channel; a secret must be a generated one"},
		{"meshirc://...", "join via invite link"}}},
	{name: "create", arg: argChan, forms: []cmdForm{{"#chan", "create a private channel, prints its invite link"}}},
	{name: "leave", aliases: []string{"part"}, bare: true, arg: argChan, forms: []cmdForm{{"[#chan]", "leave a channel"}}},
	{name: "nick", forms: []cmdForm{{"name", "change your nick"}}},
	{name: "msg", forms: []cmdForm{{"nick text", "direct message (opens a @ buffer)"}}},
	{name: "query", forms: []cmdForm{{"nick", "open a direct message buffer without sending"}}},
	{name: "close", bare: true, forms: []cmdForm{{"[buffer]", "close a DM buffer (channels: /leave)"}}},
	{name: "topic", bare: true, forms: []cmdForm{{"[text | -]", "show or set the channel topic; - removes it"}}},
	{name: "whois", aliases: []string{"wi"}, forms: []cmdForm{{"nick|nick·abcd|peerID", "who is behind a nick: fingerprint, connection, last seen, channels, earlier nicks"}}},
	{name: "ignore", bare: true, forms: []cmdForm{{"[nick|peerID]", "hide a peer's messages, drop their DMs; no argument: list"}}},
	{name: "unignore", forms: []cmdForm{{"nick|peerID", "show an ignored peer again (history comes back)"}}},
	{name: "notify", bare: true, arg: argChan, forms: []cmdForm{{"[#chan|buffer] [all|mentions|none]", "how loud a buffer is; no level: show it"}}},
	{name: "away", bare: true, forms: []cmdForm{{"[text]", "mark yourself away; without text: back"}}},
	{name: "back", bare: true, forms: []cmdForm{{"", "no longer away"}}},
	{name: "ping", bare: true, forms: []cmdForm{{"[nick]", "round trip time to a peer (in a DM: that peer)"}}},
	{name: "retry", bare: true, arg: argChan, forms: []cmdForm{{"[#chan]", "search the DHT for peers now (no channel: all)"}}},
	{name: "set", bare: true, forms: []cmdForm{{"[key [value]]", "settings: highlight, bell, downloads, autofetch (- resets)"}}},
	{name: "reply", aliases: []string{"re"}, forms: []cmdForm{{"nick[~N] text", "answer nick's last (or N-th last) message here; it is quoted above yours"}}},
	{name: "me", forms: []cmdForm{{"text", "action"}}},
	{name: "invite", forms: []cmdForm{
		{"nick|meshirc://id/… [#chan]", "send an invite by DM (to an ID card: they must be online now)"},
		{"age1… [#chan]", "make an addressed link to pass on yourself"}}},
	{name: "id", bare: true, forms: []cmdForm{{"", "show your ID card (for others' /invite)"}}},
	{name: "link", bare: true, arg: argChan, forms: []cmdForm{{"[#chan]", "show the channel invite link"}}},
	{name: "accept", bare: true, arg: argChan, forms: []cmdForm{{"[#chan]", "accept the newest invite (or the one to #chan)"}}},
	{name: "delete", aliases: []string{"del"}, bare: true, forms: []cmdForm{{"[n]", "delete your last (or n-th last) message here"}}},
	{name: "rekey", bare: true, arg: argChan, forms: []cmdForm{{"[#chan] [nick…]", "new channel key; the listed members are left out"}}},
	{name: "share", forms: []cmdForm{{"path...", "share files to the current channel (a popup lists the folder " +
		"as you type; quote or \\-escape spaces); or drop files on the terminal"}}},
	{name: "get", bare: true, forms: []cmdForm{{"[N|cid] [dir]", "download file N of this buffer (default: the newest)"}}},
	{name: "open", bare: true, forms: []cmdForm{{"[N|path]", "open file N with its program (downloads it first), or a local file"}}},
	{name: "files", bare: true, forms: []cmdForm{{"[all] [text]", "list files of this buffer (all: every buffer), filtered by name; click a line to get it"}}},
	{name: "who", aliases: []string{"names"}, bare: true, arg: argChan, forms: []cmdForm{{"[#chan]", "list who is in a channel"}}},
	{name: "peers", bare: true, forms: []cmdForm{{"", "show meshirc peers and the DHT state"}}},
	{name: "members", aliases: []string{"nicks"}, bare: true, forms: []cmdForm{{"", "show or hide the member list of channels (also F2)"}}},
	{name: "goto", aliases: []string{"buffer", "buf", "b"}, arg: argChan, forms: []cmdForm{{"N|name", "go to buffer N or by name (a popup lists matches as you type); /N also works"}}},
	{name: "art", bare: true, arg: argArt, forms: []cmdForm{
		{"name [args…]", "send an art (a text file) as a block; {me}, {1}… are filled in"},
		{"", "list the arts and where your own go"},
		{"--init", "copy the built-in arts into your art folder"}}},
	{name: "clear", bare: true, forms: []cmdForm{{"", "clear this buffer's timeline"}}},
	{name: "help", aliases: []string{"h", "?"}, bare: true, forms: []cmdForm{{"", "show this help"}}},
	{name: "quit", aliases: []string{"exit", "q"}, bare: true, forms: []cmdForm{{"", "quit meshirc"}}},
}

// lookupCmd returns the command called name (lowercase) or one of its
// aliases, or nil.
func lookupCmd(name string) *cmdSpec {
	for i := range commands {
		c := &commands[i]
		if c.name == name {
			return c
		}
		for _, a := range c.aliases {
			if a == name {
				return c
			}
		}
	}
	return nil
}

// usageOf is "/name args" of form f.
func (c *cmdSpec) usageOf(f cmdForm) string {
	if f.args == "" {
		return "/" + c.name
	}
	return "/" + c.name + " " + f.args
}

// syntax is the one-line hint shown while arguments are typed:
// "/join #chan [secret] | meshirc://...".
func (c *cmdSpec) syntax() string {
	var as []string
	for _, f := range c.forms {
		if f.args != "" {
			as = append(as, f.args)
		}
	}
	if len(as) == 0 {
		return "/" + c.name + "  (no arguments)"
	}
	return "/" + c.name + " " + strings.Join(as, " | ")
}

// cmdMatches returns the commands for the popup query q (lowercase): an
// exact name or alias first, then names starting with q, then commands
// with an alias starting with q; table order within each group.
func cmdMatches(q string) []*cmdSpec {
	var exact, byName, byAlias []*cmdSpec
	for i := range commands {
		c := &commands[i]
		switch {
		case c.name == q || (q != "" && contains(c.aliases, q)):
			exact = append(exact, c)
		case strings.HasPrefix(c.name, q):
			byName = append(byName, c)
		case anyPrefix(c.aliases, q):
			byAlias = append(byAlias, c)
		}
	}
	return append(append(exact, byName...), byAlias...)
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

// helpKeys follows the command list in /help.
var helpKeys = []string{
	"keys: Ctrl+N/Ctrl+P or Alt+1..9 switch buffers, Ctrl+X or Alt+A: next buffer",
	"      with unread messages (mentions and DMs first); PgUp/PgDn scroll,",
	"      End or Ctrl+End back to the bottom; Up/Down input history; Ctrl+C quits",
	"      Ctrl+G types \"/goto \": a popup lists buffers matching what follows,",
	"      Enter goes to the selected one",
	"      F2 shows or hides the member list",
	"      Tab completes /commands, #channels, nicks and /share paths",
	"      / at the line start lists commands, : at a word start picks an emoticon",
	"      (Up/Down select, Tab/Enter insert, Esc closes)",
	"mouse: click a buffer to switch, an invite to accept it, a #channel to go",
	"       there, a file to download or open it, \"new below\" to go down,",
	"       a member to message them; wheel scrolls; hold Shift while dragging",
	"       to select text",
}

const helpUsageW = 23 // usage column of /help

// helpLines is shown by /help.
var helpLines = buildHelp()

func buildHelp() []string {
	out := []string{"commands:"}
	for i := range commands {
		c := &commands[i]
		for _, f := range c.forms {
			u := c.usageOf(f)
			if len([]rune(u)) > helpUsageW {
				out = append(out, "  "+u, fmt.Sprintf("  %-*s %s", helpUsageW, "", f.desc))
				continue
			}
			out = append(out, fmt.Sprintf("  %-*s %s", helpUsageW, u, f.desc))
		}
	}
	return append(out, helpKeys...)
}
