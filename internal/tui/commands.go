package tui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"github.com/thegriglat/meshirc/internal/crypto"
)

// CmdKind identifies a parsed input line.
type CmdKind int

// Command kinds.
const (
	CmdNone     CmdKind = iota // empty line: do nothing
	CmdText                    // plain text for the current buffer (Text)
	CmdJoin                    // Channel, Secret
	CmdJoinLink                // Link
	CmdCreate                  // Channel
	CmdPart                    // Channel ("" = current buffer)
	CmdNick                    // Nick
	CmdMsg                     // Target, Text
	CmdMe                      // Text
	CmdInvite                  // Target, Channel ("" = current buffer)
	CmdLink                    // Channel ("" = current buffer)
	CmdShare                   // Paths (~ expanded, file:// decoded)
	CmdGet                     // Num (file number) or CID (CID or prefix); neither = newest file; Dir (~ expanded, "" = default)
	CmdWho                     // Channel ("" = current buffer)
	CmdID                      // show own ID card
	CmdPeers
	CmdHelp
	CmdQuit
	CmdClear
	CmdAccept // Channel ("" = newest pending invite, current buffer first)
	CmdOpen   // Num (0 = newest file of the buffer)
	CmdFiles  // All: every buffer (else the current one); Text: part of the file name to look for ("" = all files)
	CmdDelete // N: delete the N-th last own message of the current buffer (1 = last)
	CmdRekey  // Channel ("" = current buffer), Nicks: members to exclude
	CmdTopic  // Text: new topic ("" = show the current one); Clear: remove the topic
	CmdClose  // Target: buffer to close ("" = current one)
	CmdQuery  // Target: nick, nick·abcd or peer ID whose DM buffer to open
)

// Command is the result of parsing one input line. Only the fields relevant
// to Kind are set.
type Command struct {
	Kind    CmdKind
	Channel string
	Secret  string
	Link    string
	Nick    string
	Target  string
	Text    string
	Paths   []string
	Num     int
	CID     string
	Dir     string
	N       int
	Nicks   []string
	All     bool
	Clear   bool
}

// LinkScheme is the prefix of invite links accepted by /join.
const LinkScheme = "meshirc://"

// homeDir is overridable in tests.
var homeDir = os.UserHomeDir

// helpLines is shown by /help.
var helpLines = []string{
	"commands:",
	"  /join #chan [secret]    join a public channel; a secret must be a generated one",
	"  /join meshirc://...     join via invite link",
	"  /create #chan           create a private channel, prints its invite link",
	"  /part [#chan]           leave a channel",
	"  /nick name              change your nick",
	"  /msg nick text          direct message (opens a @ buffer)",
	"  /me text                action",
	"  /invite nick [#chan]    send an invite link by DM",
	"  /invite age1…|meshirc://id/… [#chan]",
	"                          make an addressed link to pass on yourself",
	"  /id                     show your ID card (for others' /invite)",
	"  /link [#chan]           show the channel invite link",
	"  /accept [#chan]         accept the newest invite (or the one to #chan)",
	"  /delete [n]             delete your last (or n-th last) message here",
	"  /rekey [#chan] [nick…]  new channel key; the listed members are left out",
	"  /topic [text]           show or set the channel topic; /topic - removes it",
	"  /query nick             open a direct message buffer without sending",
	"  /close [buffer]         close a DM buffer (channels: /part)",
	"  /share path...          share files to the current channel (Tab completes,",
	"                          quote or \\-escape spaces); or drop files on the terminal",
	"  /get [N|cid] [dir]      download file N of this buffer (default: the newest)",
	"  /open [N]               open file N with its program (downloads it first)",
	"  /files [all] [text]     list the files of this buffer (all: of every buffer),",
	"                          only those whose name contains text; click a line to get it",
	"  /who [#chan]  /peers  /clear  /help  /quit",
	"keys: Ctrl+N/Ctrl+P or Alt+1..9 switch buffers, PgUp/PgDn scroll,",
	"      Tab completes nicks and /share paths, Up/Down input history, Ctrl+C quits",
	"      : at a word start picks an emoticon (Tab/Enter inserts, Esc closes)",
	"mouse: click a buffer to switch, an invite to accept it, a #channel to go",
	"       there, a file to download or open it; wheel scrolls;",
	"       hold Shift while dragging to select text",
}

// ParseCommand parses one input line into a Command. Lines not starting with
// '/' are plain text; "//text" sends the literal "/text".
func ParseCommand(line string) (Command, error) {
	if strings.TrimSpace(line) == "" {
		return Command{Kind: CmdNone}, nil
	}
	if !strings.HasPrefix(line, "/") {
		return Command{Kind: CmdText, Text: line}, nil
	}
	if strings.HasPrefix(line, "//") {
		return Command{Kind: CmdText, Text: line[1:]}, nil
	}
	name, rest := nextToken(line[1:])
	name = strings.ToLower(name)
	args := strings.Fields(rest)

	switch name {
	case "join", "j":
		if len(args) == 0 {
			return Command{}, usage("/join #chan [secret] | /join meshirc://...")
		}
		if strings.HasPrefix(strings.ToLower(args[0]), LinkScheme) {
			if len(args) > 1 {
				return Command{}, usage("/join meshirc://...")
			}
			return Command{Kind: CmdJoinLink, Link: args[0]}, nil
		}
		if len(args) > 2 {
			return Command{}, usage("/join #chan [secret]")
		}
		ch, err := NormalizeChannel(args[0])
		if err != nil {
			return Command{}, err
		}
		c := Command{Kind: CmdJoin, Channel: ch}
		if len(args) == 2 {
			if err := crypto.CheckSecret(args[1]); err != nil {
				return Command{}, err
			}
			c.Secret = args[1]
		}
		return c, nil

	case "create":
		if len(args) != 1 {
			return Command{}, usage("/create #chan")
		}
		ch, err := NormalizeChannel(args[0])
		if err != nil {
			return Command{}, err
		}
		return Command{Kind: CmdCreate, Channel: ch}, nil

	case "part", "leave":
		return optChannel(CmdPart, args, "/part [#chan]")

	case "accept":
		return optChannel(CmdAccept, args, "/accept [#chan]")

	case "link":
		return optChannel(CmdLink, args, "/link [#chan]")

	case "who", "names":
		return optChannel(CmdWho, args, "/who [#chan]")

	case "nick":
		if len(args) != 1 {
			return Command{}, usage("/nick name")
		}
		return Command{Kind: CmdNick, Nick: args[0]}, nil

	case "topic", "close", "query":
		return parseTopicCmds(name, rest)

	case "msg":
		target, text := nextToken(rest)
		text = strings.TrimSpace(text)
		if target == "" || text == "" {
			return Command{}, usage("/msg target text")
		}
		return Command{Kind: CmdMsg, Target: target, Text: text}, nil

	case "me":
		text := strings.TrimSpace(rest)
		if text == "" {
			return Command{}, usage("/me text")
		}
		return Command{Kind: CmdMe, Text: text}, nil

	case "invite":
		// The target is passed verbatim: a nick, peer ID, age recipient
		// (age1…) or ID card (meshirc://id/…); never normalised.
		if len(args) < 1 || len(args) > 2 {
			return Command{}, usage("/invite nick|age1…|meshirc://id/… [#chan]")
		}
		c := Command{Kind: CmdInvite, Target: args[0]}
		if len(args) == 2 {
			ch, err := NormalizeChannel(args[1])
			if err != nil {
				return Command{}, err
			}
			c.Channel = ch
		}
		return c, nil

	case "share":
		paths := shareArgs(rest)
		if len(paths) == 0 {
			return Command{}, usage("/share path...")
		}
		return Command{Kind: CmdShare, Paths: paths}, nil

	case "get":
		// A number is a file number of the buffer: CIDs never consist of
		// digits only (CIDv1 starts with a multibase letter, v0 with Qm).
		ref, dir := nextToken(rest)
		c := Command{Kind: CmdGet}
		if ref != "" {
			n, isNum, err := fileNum(ref)
			if err != nil {
				return Command{}, err
			}
			if isNum {
				c.Num = n
			} else {
				c.CID = ref
			}
		}
		if dir = strings.TrimSpace(dir); dir != "" {
			c.Dir = expandHome(dir)
		}
		return c, nil

	case "open":
		c := Command{Kind: CmdOpen}
		switch len(args) {
		case 0:
		case 1:
			n, isNum, err := fileNum(args[0])
			if err != nil {
				return Command{}, err
			}
			if !isNum {
				return Command{}, usage("/open [N]")
			}
			c.Num = n
		default:
			return Command{}, usage("/open [N]")
		}
		return c, nil

	case "files":
		c := Command{Kind: CmdFiles}
		first, more := nextToken(rest)
		if strings.EqualFold(first, "all") {
			c.All, rest = true, more
		}
		c.Text = strings.TrimSpace(rest)
		return c, nil

	case "delete", "del":
		c := Command{Kind: CmdDelete, N: 1}
		switch len(args) {
		case 0:
		case 1:
			n, err := strconv.Atoi(args[0])
			if err != nil || n < 1 {
				return Command{}, usage("/delete [n]  (n ≥ 1: n-th last own message)")
			}
			c.N = n
		default:
			return Command{}, usage("/delete [n]")
		}
		return c, nil

	case "rekey":
		c := Command{Kind: CmdRekey}
		if len(args) > 0 && strings.HasPrefix(args[0], "#") {
			ch, err := NormalizeChannel(args[0])
			if err != nil {
				return Command{}, err
			}
			c.Channel, args = ch, args[1:]
		}
		c.Nicks = args
		return c, nil

	case "id":
		if len(args) != 0 {
			return Command{}, usage("/id")
		}
		return Command{Kind: CmdID}, nil
	case "peers":
		return Command{Kind: CmdPeers}, nil
	case "help", "h", "?":
		return Command{Kind: CmdHelp}, nil
	case "quit", "exit", "q":
		return Command{Kind: CmdQuit}, nil
	case "clear":
		return Command{Kind: CmdClear}, nil
	case "":
		return Command{}, errors.New("empty command (use // to send a line starting with /)")
	}
	return Command{}, fmt.Errorf("unknown command /%s (try /help)", name)
}

func optChannel(kind CmdKind, args []string, u string) (Command, error) {
	switch len(args) {
	case 0:
		return Command{Kind: kind}, nil
	case 1:
		ch, err := NormalizeChannel(args[0])
		if err != nil {
			return Command{}, err
		}
		return Command{Kind: kind, Channel: ch}, nil
	}
	return Command{}, usage(u)
}

// NormalizeChannel adds a leading '#' if missing and rejects empty names or
// names containing whitespace, commas or control characters.
func NormalizeChannel(s string) (string, error) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "#") {
		s = "#" + s
	}
	if len(s) < 2 {
		return "", errors.New("empty channel name")
	}
	for _, r := range s[1:] {
		if r == ',' || unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", fmt.Errorf("invalid channel name %q", s)
		}
	}
	return s, nil
}

// fileNum parses a file number ("3", also "[3]" and "#3" as shown in the
// timeline). isNum is false for anything that is not digits.
func fileNum(s string) (n int, isNum bool, err error) {
	s = strings.TrimPrefix(strings.TrimSuffix(strings.TrimPrefix(s, "["), "]"), "#")
	if s == "" || strings.TrimFunc(s, func(r rune) bool { return r >= '0' && r <= '9' }) != "" {
		return 0, false, nil
	}
	n, err = strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, true, fmt.Errorf("no file number %s", s)
	}
	return n, true, nil
}

func usage(u string) error { return errors.New("usage: " + u) }

// nextToken splits off the first whitespace-separated token of s; rest keeps
// its inner spacing (leading whitespace removed).
func nextToken(s string) (tok, rest string) {
	s = strings.TrimLeftFunc(s, unicode.IsSpace)
	i := strings.IndexFunc(s, unicode.IsSpace)
	if i < 0 {
		return s, ""
	}
	return s[:i], strings.TrimLeftFunc(s[i:], unicode.IsSpace)
}

func expandHome(p string) string {
	if p != "~" && !strings.HasPrefix(p, "~/") {
		return p
	}
	h, err := homeDir()
	if err != nil || h == "" {
		return p
	}
	if p == "~" {
		return h
	}
	return filepath.Join(h, p[2:])
}
