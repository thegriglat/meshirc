package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thegriglat/meshirc/internal/chat"
	"github.com/thegriglat/meshirc/internal/model"
)

const pid = "12D3KooWEcHnVnsEDFnc3bGiCXNErhb9YK7coBF16Q6BdDCrioc4"

func TestFormatEvent(t *testing.T) {
	msg := func(kind, text string, f *model.FileRef) *model.Message {
		return &model.Message{Buffer: "#c", Author: pid, Nick: "bob", Kind: kind, Text: text, File: f}
	}
	cases := []struct {
		ev   chat.Event
		want string
	}{
		{chat.Event{Type: chat.EvMessage, Buffer: "#c", Msg: msg(model.KindText, "hi\nthere\\", nil)}, `MSG #c bob·ioc4: hi\nthere\\`},
		{chat.Event{Type: chat.EvMessage, Buffer: "#c", Msg: msg(model.KindAction, "waves", nil)}, "ACTION #c bob·ioc4 waves"},
		{chat.Event{Type: chat.EvMessage, Buffer: "#c", Msg: msg(model.KindFile, "", &model.FileRef{CID: "bafyx", Name: "a b.txt", Size: 5})}, `FILE #c "a b.txt" 5 bafyx bob·ioc4`},
		{chat.Event{Type: chat.EvMessage, Buffer: "#c", Msg: msg(model.KindFile, "", &model.FileRef{CID: "bafyx", Name: "ab.txt", Size: 5})}, `FILE #c ab.txt 5 bafyx bob·ioc4`},
		{chat.Event{Type: chat.EvMessage, Buffer: "@" + pid, Msg: &model.Message{Buffer: "@" + pid, Author: pid, Nick: "bob", Kind: model.KindInvite, Text: "meshirc://join/x"}}, "INVITE @" + pid + " bob·ioc4 meshirc://join/x"},
		{chat.Event{Type: chat.EvNotice, Text: "hello"}, "NOTICE * hello"},
		{chat.Event{Type: chat.EvWarning, Buffer: "#c", Text: "nick x"}, "WARNING #c nick x"},
		{chat.Event{Type: chat.EvError, Buffer: "#c", Text: "bad\tthing"}, `ERROR #c bad\tthing`},
		{chat.Event{Type: chat.EvJoined, Buffer: "#c"}, "JOINED #c"},
		{chat.Event{Type: chat.EvParted, Buffer: "#c"}, "PARTED #c"},
		{chat.Event{Type: chat.EvDMOpened, Buffer: "@" + pid, Text: "bob"}, "DM @" + pid + " bob"},
		{chat.Event{Type: chat.EvPeers, Count: 3}, "PEERS * 3"},
		{chat.Event{Type: chat.EvPeers, Buffer: "#c", Count: 1}, "PEERS #c 1"},
		{chat.Event{Type: chat.EvNick, Text: "neo"}, "NICK neo"},
		{chat.Event{Type: chat.EvTransfer, Buffer: "#c", Text: "saved /x (1 B)"}, "TRANSFER #c saved /x (1 B)"},
	}
	for _, c := range cases {
		if got := formatEvent(c.ev); got != c.want {
			t.Errorf("formatEvent = %q, want %q", got, c.want)
		}
	}
}

// proc is a running headless meshirc with its stdout lines collected.
type proc struct {
	t     *testing.T
	name  string
	cmd   *exec.Cmd
	stdin io.WriteCloser

	mu      sync.Mutex
	lines   []string
	changed chan struct{}
	done    chan struct{}
}

func start(t *testing.T, bin, name string, args ...string) *proc {
	t.Helper()
	dir := t.TempDir()
	args = append([]string{"--headless", "--no-dht", "--no-mdns", "--data", dir, "--nick", name,
		"--downloads", filepath.Join(dir, "dl")}, args...)
	cmd := exec.Command(bin, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = &prefixWriter{t: t, prefix: name + " stderr: "}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	p := &proc{t: t, name: name, cmd: cmd, stdin: stdin, changed: make(chan struct{}, 1), done: make(chan struct{})}
	go func() {
		defer close(p.done)
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			p.mu.Lock()
			p.lines = append(p.lines, sc.Text())
			p.mu.Unlock()
			select {
			case p.changed <- struct{}{}:
			default:
			}
		}
	}()
	t.Cleanup(func() {
		stdin.Close()
		select {
		case <-p.done:
		case <-time.After(20 * time.Second):
			cmd.Process.Kill()
		}
		cmd.Wait()
	})
	return p
}

type prefixWriter struct {
	t      *testing.T
	prefix string
}

func (w *prefixWriter) Write(b []byte) (int, error) {
	for _, l := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		w.t.Log(w.prefix + l)
	}
	return len(b), nil
}

func (p *proc) send(line string) {
	p.t.Helper()
	if _, err := fmt.Fprintln(p.stdin, line); err != nil {
		p.t.Fatalf("%s: write: %v", p.name, err)
	}
}

// wait returns the submatches of the first output line matching re.
func (p *proc) wait(re string) []string {
	p.t.Helper()
	rx := regexp.MustCompile(re)
	deadline := time.After(60 * time.Second)
	for {
		p.mu.Lock()
		for _, l := range p.lines {
			if m := rx.FindStringSubmatch(l); m != nil {
				p.mu.Unlock()
				return m
			}
		}
		p.mu.Unlock()
		select {
		case <-p.changed:
		case <-time.After(200 * time.Millisecond):
		case <-deadline:
			p.mu.Lock()
			out := strings.Join(p.lines, "\n")
			p.mu.Unlock()
			p.t.Fatalf("%s: no line matching %q; output:\n%s", p.name, re, out)
		}
	}
}

func TestHeadlessSmoke(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the binary")
	}
	bin := filepath.Join(t.TempDir(), "meshirc")
	build := exec.Command("go", "build", "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	a := start(t, bin, "alice")
	addr := a.wait(`^ADDR (/ip4/127\.0\.0\.1/\S+)$`)[1]
	aid := a.wait(`^SELF (\S+)$`)[1]
	b := start(t, bin, "bob", "--connect", addr)
	bid := b.wait(`^SELF (\S+)$`)[1]
	b.wait(`^PEERS \* [1-9]`)

	a.send("/create #smoke")
	a.wait(`^OK created #smoke$`)
	a.wait(`^JOINED #smoke$`)
	a.send("/invite " + bid + " #smoke") // the link travels only by DM
	a.wait(`^OK invited ` + bid + ` to #smoke$`)
	a.wait(`^DM @` + bid + ` `) // the invite opened the DM buffer
	link := b.wait(`^INVITE @` + aid + ` alice·\S{4} (meshirc://join/smoke\?\S+)$`)[1]
	b.send("/join " + link)
	b.wait(`^JOINED #smoke$`)
	b.wait(`^BUFFER #smoke$`)
	a.wait(`^PEERS #smoke 1$`)

	a.send("hello from alice")
	b.wait(`^MSG #smoke alice·` + aid[len(aid)-4:] + `: hello from alice$`)
	b.send("/me waves")
	a.wait(`^ACTION #smoke bob·\S{4} waves$`)
	a.send("/topic smoke   test")
	b.wait(`^SETTOPIC #smoke alice·\S{4} smoke   test$`)
	b.wait(`^TOPIC #smoke alice·\S{4} \d{4}-\d\d-\d\dT\S+ smoke   test$`)
	a.send("/query bob")
	a.wait(`^BUFFER @\S+$`)
	a.send("/close")
	a.wait(`^BUFFER \*$`)
	a.send("/goto #smoke")

	src := filepath.Join(t.TempDir(), "note.txt")
	os.WriteFile(src, []byte("file body"), 0o600)
	a.send("/share " + src)
	cid := b.wait(`^FILE #smoke note\.txt 9 (\S+) alice·`)[1]
	b.send("/files NOTE")
	b.wait(`^FILES #smoke note\.txt 9 ` + cid + ` alice·\S{4} \d{4}-\d\d-\d\dT`)
	b.wait(`^OK 1 files$`)
	b.send("/files all nothing")
	b.wait(`^OK 0 files$`)
	b.send("/get " + cid[:10])
	path := b.wait(`^TRANSFER #smoke saved (.+) \(9 B\)$`)[1]
	if got, err := os.ReadFile(path); err != nil || string(got) != "file body" {
		t.Fatalf("downloaded %q: %v", got, err)
	}

	b.send("/msg alice psst")
	a.wait(`^MSG @\S+ bob·\S{4}: psst$`)
	b.send("/who #smoke")
	b.wait(`^WHO #smoke bob·\S{4} alice·\S{4}$`)
	b.send("/whois alice")
	b.wait(`^WHOIS ` + aid + ` nick=alice fp=[0-9a-f]{4}(-[0-9a-f]{4}){4} age=age1\S+ conn=direct last=\S+ channels=#smoke was=- ignored=no$`)
	b.send("/ignore alice")
	b.wait(`^OK ignoring ` + aid)
	a.send("you cannot hear me")
	a.send("/msg bob nor here")
	a.wait(`^MSG #smoke alice·\S{4}: you cannot hear me$`)
	a.wait(`^MSG @\S+ alice·\S{4}: nor here$`) // the DM is delivered
	time.Sleep(time.Second)                    // and the channel line surely too
	b.send("/ignore")
	b.wait(`^IGNORED ` + aid + ` alice·`)
	b.send("/unignore alice")
	b.wait(`^OK unignored ` + aid)
	a.send("/goto #smoke")
	a.send("now you can")
	b.wait(`^MSG #smoke alice·\S{4}: now you can$`)
	b.mu.Lock()
	for _, l := range b.lines {
		if strings.Contains(l, "cannot hear me") || strings.Contains(l, "nor here") {
			t.Errorf("ignored line shown: %s", l)
		}
	}
	b.mu.Unlock()
	b.send("/goto #smoke")
	b.send("/history 20")
	b.wait(`^HIST #smoke \S+ alice·\S{4}: you cannot hear me$`)
	b.send("/notify #smoke mentions")
	b.wait(`^NOTIFY #smoke mentions$`)
	b.send("/notify")
	b.wait(`^NOTIFY #smoke mentions$`)
	b.send("/bogus")
	b.wait(`^ERROR \* unknown command`)

	a.send("/away lunch")
	a.wait(`^AWAY ` + aid + ` lunch$`)
	b.wait(`^AWAY ` + aid + ` lunch$`)
	b.send("/ping alice")
	b.wait(`^PONG ` + aid + ` \d+ direct$`)
	b.send("/retry")
	b.wait(`^ERROR \* .*no DHT`)
	b.send("/set autofetch 7")
	b.wait(`^SET autofetch 7$`)
	b.send("/set bell loud")
	b.wait(`^ERROR \* bell: want on or off`)
	// --downloads given: the setting is saved but the flag stays in effect
	b.send("/set downloads /tmp")
	b.wait(`^SET downloads .*/dl$`)
	b.send("/quit")
	select {
	case <-b.done:
	case <-time.After(20 * time.Second):
		t.Fatal("bob did not quit")
	}
}

func TestWhoisLine(t *testing.T) {
	w := chat.WhoisInfo{PeerID: pid, Nick: "bob", Fingerprint: "aaaa bbbb cccc dddd eeee", Conn: "relay (limited)",
		PastNicks: []string{"b", "bb"}, Ignored: true}
	want := "WHOIS " + pid + " nick=bob fp=aaaa-bbbb-cccc-dddd-eeee age=- conn=limited last=- channels=- was=b,bb ignored=yes"
	if got := whoisLine(w); got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
	w = chat.WhoisInfo{PeerID: pid, Self: true, LastSeen: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), Channels: []string{"#a", "#b"}}
	if got := whoisLine(w); !strings.Contains(got, "conn=self last=2026-01-02T03:04:05Z channels=#a,#b") {
		t.Fatal(got)
	}
}
