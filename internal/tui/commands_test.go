package tui

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseCommand(t *testing.T) {
	old := homeDir
	homeDir = func() (string, error) { return "/home/u", nil }
	defer func() { homeDir = old }()

	tests := []struct {
		in      string
		want    Command
		wantErr string
	}{
		{"", Command{Kind: CmdNone}, ""},
		{"   ", Command{Kind: CmdNone}, ""},
		{"hello world", Command{Kind: CmdText, Text: "hello world"}, ""},
		{"  indented  text ", Command{Kind: CmdText, Text: "  indented  text "}, ""},
		{"//slash", Command{Kind: CmdText, Text: "/slash"}, ""},
		{"/", Command{}, "empty command"},
		{"/bogus x", Command{}, "unknown command /bogus"},

		{"/join #go", Command{Kind: CmdJoin, Channel: "#go"}, ""},
		{"/join go", Command{Kind: CmdJoin, Channel: "#go"}, ""},
		{"/JOIN   go   AAECAwQFBgcICQoLDA0ODw  ", Command{Kind: CmdJoin, Channel: "#go", Secret: "AAECAwQFBgcICQoLDA0ODw"}, ""},
		{"/join #go s3cret", Command{}, "too weak"},
		{"/j #go", Command{Kind: CmdJoin, Channel: "#go"}, ""},
		{"/join", Command{}, "usage: /join"},
		{"/join #", Command{}, "empty channel"},
		{"/join #a,b", Command{}, "invalid channel"},
		{"/join #a b c", Command{}, "usage: /join"},
		{"/join meshirc://join/go?k=abc&p=12D3", Command{Kind: CmdJoinLink, Link: "meshirc://join/go?k=abc&p=12D3"}, ""},
		{"/join   MESHIRC://join/go  ", Command{Kind: CmdJoinLink, Link: "MESHIRC://join/go"}, ""},
		{"/join meshirc://join/go extra", Command{}, "usage: /join meshirc"},

		{"/create secret", Command{Kind: CmdCreate, Channel: "#secret"}, ""},
		{"/create", Command{}, "usage: /create"},
		{"/create a b", Command{}, "usage: /create"},

		{"/accept", Command{Kind: CmdAccept}, ""},
		{"/accept badboys", Command{Kind: CmdAccept, Channel: "#badboys"}, ""},
		{"/ACCEPT #badboys", Command{Kind: CmdAccept, Channel: "#badboys"}, ""},
		{"/accept #a #b", Command{}, "usage: /accept"},

		{"/leave", Command{Kind: CmdPart}, ""},
		{"/leave go", Command{Kind: CmdPart, Channel: "#go"}, ""},
		{"/leave #a #b", Command{}, "usage: /leave"},

		{"/nick bob", Command{Kind: CmdNick, Nick: "bob"}, ""},
		{"/nick", Command{}, "usage: /nick"},
		{"/nick a b", Command{}, "usage: /nick"},

		{"/msg alice hi  there ", Command{Kind: CmdMsg, Target: "alice", Text: "hi  there"}, ""},
		{"/msg   alice    hi", Command{Kind: CmdMsg, Target: "alice", Text: "hi"}, ""},
		{"/msg alice", Command{}, "usage: /msg"},
		{"/msg alice    ", Command{}, "usage: /msg"},
		{"/msg", Command{}, "usage: /msg"},

		{"/me waves  hard", Command{Kind: CmdMe, Text: "waves  hard"}, ""},
		{"/me   ", Command{}, "usage: /me"},

		{"/invite bob", Command{Kind: CmdInvite, Target: "bob"}, ""},
		{"/invite bob go", Command{Kind: CmdInvite, Target: "bob", Channel: "#go"}, ""},
		{"/invite", Command{}, "usage: /invite"},
		{"/invite a b c", Command{}, "usage: /invite"},
		{"/invite age1QL3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p #Go",
			Command{Kind: CmdInvite, Target: "age1QL3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p", Channel: "#Go"}, ""},
		{"/invite   meshirc://id/12D3KooWAbC?age=age1xYz  ",
			Command{Kind: CmdInvite, Target: "meshirc://id/12D3KooWAbC?age=age1xYz"}, ""},
		{"/INVITE MESHIRC://id/12D3KooWAbC?age=age1xYz #a",
			Command{Kind: CmdInvite, Target: "MESHIRC://id/12D3KooWAbC?age=age1xYz", Channel: "#a"}, ""},

		{"/id", Command{Kind: CmdID}, ""},
		{"/ID  ", Command{Kind: CmdID}, ""},
		{"/id bob", Command{}, "usage: /id"},

		{"/link", Command{Kind: CmdLink}, ""},
		{"/link #go", Command{Kind: CmdLink, Channel: "#go"}, ""},

		// paths that do not exist: shell-like words (existing ones are
		// covered by TestShareArgs)
		{"/share ~/docs/my file.pdf", Command{Kind: CmdShare, Paths: []string{"/home/u/docs/my", "file.pdf"}}, ""},
		{`/share "~/docs/my file.pdf"`, Command{Kind: CmdShare, Paths: []string{"/home/u/docs/my file.pdf"}}, ""},
		{`/share ~/my\ file.pdf 'b c'`, Command{Kind: CmdShare, Paths: []string{"/home/u/my file.pdf", "b c"}}, ""},
		{"/share /tmp/x", Command{Kind: CmdShare, Paths: []string{"/tmp/x"}}, ""},
		{"/share ~", Command{Kind: CmdShare, Paths: []string{"/home/u"}}, ""},
		{"/share ~bob/x", Command{Kind: CmdShare, Paths: []string{"~bob/x"}}, ""},
		{"/share", Command{}, "usage: /share"},
		{"/share   ", Command{}, "usage: /share"},

		{"/get bafybeiabc", Command{Kind: CmdGet, CID: "bafybeiabc"}, ""},
		{"/get  bafy   ~/dl ", Command{Kind: CmdGet, CID: "bafy", Dir: "/home/u/dl"}, ""},
		{"/get", Command{Kind: CmdGet}, ""},
		{"/get 3", Command{Kind: CmdGet, Num: 3}, ""},
		{"/get [12]", Command{Kind: CmdGet, Num: 12}, ""},
		{"/get 3 ~/dl", Command{Kind: CmdGet, Num: 3, Dir: "/home/u/dl"}, ""},
		{"/get 0", Command{}, "no file number 0"},
		{"/get 99999999999999999999", Command{}, "no file number"},
		{"/get QmYwAPJzv5", Command{Kind: CmdGet, CID: "QmYwAPJzv5"}, ""},

		{"/open", Command{Kind: CmdOpen}, ""},
		{"/open 2", Command{Kind: CmdOpen, Num: 2}, ""},
		{"/open bafy", Command{}, "usage: /open"},
		{"/open 1 2", Command{}, "usage: /open"},
		{"/files", Command{Kind: CmdFiles}, ""},
		{"/files Report Q3 ", Command{Kind: CmdFiles, Text: "Report Q3"}, ""},
		{"/files ALL", Command{Kind: CmdFiles, All: true}, ""},
		{"/files all .PDF", Command{Kind: CmdFiles, All: true, Text: ".PDF"}, ""},
		{"/files allx", Command{Kind: CmdFiles, Text: "allx"}, ""},

		{"/who", Command{Kind: CmdWho}, ""},
		{"/who go", Command{Kind: CmdWho, Channel: "#go"}, ""},
		{"/peers", Command{Kind: CmdPeers}, ""},
		{"/help", Command{Kind: CmdHelp}, ""},
		{"/quit", Command{Kind: CmdQuit}, ""},
		{"/exit", Command{Kind: CmdQuit}, ""},
		{"/clear", Command{Kind: CmdClear}, ""},
	}
	for _, tt := range tests {
		got, err := ParseCommand(tt.in)
		if tt.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("ParseCommand(%q) err = %v, want containing %q", tt.in, err, tt.wantErr)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseCommand(%q) unexpected err %v", tt.in, err)
			continue
		}
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("ParseCommand(%q) = %+v, want %+v", tt.in, got, tt.want)
		}
	}
}

func TestNormalizeChannel(t *testing.T) {
	for in, want := range map[string]string{"go": "#go", "#go": "#go", " x ": "#x", "#ünï": "#ünï"} {
		got, err := NormalizeChannel(in)
		if err != nil || got != want {
			t.Errorf("NormalizeChannel(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "#", "a b", "a\x01"} {
		if _, err := NormalizeChannel(in); err == nil {
			t.Errorf("NormalizeChannel(%q): want error", in)
		}
	}
}

func TestJoinPublicWarns(t *testing.T) {
	m, fb := setupDemo(t, 0)
	enter(m, "/join #lobby")
	pump(m, fb)
	if m.current().name != "#lobby" || !strings.Contains(flatText(bufText(m, m.current())), "public channel: anyone") {
		t.Fatalf("no warning:\n%s", bufText(m, m.current()))
	}
	enter(m, "/join #lobby")
	pump(m, fb)
	if n := strings.Count(flatText(bufText(m, m.current())), "public channel: anyone"); n != 1 {
		t.Fatalf("warned %d times", n)
	}
}
