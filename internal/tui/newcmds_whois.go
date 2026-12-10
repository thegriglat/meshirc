package tui

// newCmdsWhois describes /whois, /ignore, /unignore and /notify for the
// command table (suggestion popup, Tab completion of arguments). Args name
// the kind of each argument in order.
var newCmdsWhois = []struct {
	Name, Usage, Desc string
	Args              []string
}{
	{"whois", "/whois nick|nick·abcd|peerID",
		"who is behind a nick: key fingerprint, connection, last seen, shared channels, earlier nicks",
		[]string{"nick"}},
	{"ignore", "/ignore [nick|peerID]",
		"hide a peer's messages, drop their DMs and invites; no argument: list the ignored",
		[]string{"nick"}},
	{"unignore", "/unignore nick|peerID",
		"show an ignored peer again (their hidden history comes back)",
		[]string{"nick"}},
	{"notify", "/notify [#chan|buffer] [all|mentions|none]",
		"how loud a buffer is: all, only mentions and DMs, or nothing; no level: show it",
		[]string{"buffer", "level(all|mentions|none)"}},
}
