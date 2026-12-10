package tui

// newCmdsMisc describes /away, /back, /ping, /retry and /set for the
// command table (suggestion popup, Tab completion of arguments). Args per
// position: "nick", "channel", "text", "setkey", "none". The /set keys are
// chat.SettingKeys(): highlight, bell, downloads, autofetch.
var newCmdsMisc = []struct {
	Name, Usage, Desc string
	Args              []string
}{
	{Name: "away", Usage: "/away [text]", Desc: "mark yourself away; without text: back", Args: []string{"text"}},
	{Name: "back", Usage: "/back", Desc: "no longer away", Args: []string{"none"}},
	{Name: "ping", Usage: "/ping [nick]", Desc: "round trip time to a peer (in a DM: that peer)", Args: []string{"nick"}},
	{Name: "retry", Usage: "/retry [#chan]", Desc: "search the DHT for peers now (no channel: all)", Args: []string{"channel"}},
	{Name: "set", Usage: "/set [key [value]]", Desc: "settings: highlight, bell, downloads, autofetch (- resets)",
		Args: []string{"setkey", "text"}},
}

// setKeyValues are the completions of a /set value per key ("" = free).
var setKeyValues = map[string][]string{
	"bell":      {"on", "off"},
	"autofetch": {"0", "10", "50", "100"},
}
