package tui

// newCmdsTopic describes /topic, /query and /close for the command table
// (popup hints and Tab completion of arguments); to be merged into it.
// Args: the kind of each argument for completion ("nick", "channel",
// "buffer", "text", "none").
var newCmdsTopic = []struct {
	Name, Usage, Desc string
	Args              []string
}{
	{Name: "topic", Usage: "/topic [text | -]", Desc: "show or set the channel topic; - removes it", Args: []string{"text"}},
	{Name: "query", Usage: "/query nick", Desc: "open a direct message buffer without sending", Args: []string{"nick"}},
	{Name: "close", Usage: "/close [buffer]", Desc: "close a DM buffer (channels: /part)", Args: []string{"buffer"}},
}
