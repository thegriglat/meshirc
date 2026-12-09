package invite

import (
	"crypto/rand"
	"strings"
	"testing"

	lcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
)

func testPeerID(t *testing.T) string {
	t.Helper()
	_, pub, err := lcrypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return id.String()
}

func TestRoundTrip(t *testing.T) {
	pid := testPeerID(t)
	cases := []Invite{
		{Channel: "#devs"},
		{Channel: "#devs", Secret: "s3cr3t-_AbC"},
		{Channel: "#devs", Inviter: pid},
		{Channel: "#devs", Secret: "a+b/c=d&e?f#g", Inviter: pid},
		{Channel: "#канал", Secret: "x"},
		{Channel: "#日本語チャンネル", Inviter: pid},
		{Channel: "#emoji🎉"},
		{Channel: "#a/b?c%d"},
		{Channel: "##double"},
		{Channel: "#" + strings.Repeat("x", 63)},
	}
	for _, want := range cases {
		t.Run(want.Channel, func(t *testing.T) {
			s := want.String()
			if !strings.HasPrefix(s, "meshirc://join/") {
				t.Fatalf("bad prefix: %s", s)
			}
			if want.Secret == "" && strings.Contains(s, "k=") {
				t.Errorf("public invite contains k=: %s", s)
			}
			if want.Inviter == "" && strings.Contains(s, "p=") {
				t.Errorf("invite without inviter contains p=: %s", s)
			}
			got, err := Parse(s)
			if err != nil {
				t.Fatalf("Parse(%q): %v", s, err)
			}
			if got != want {
				t.Fatalf("Parse(%q) = %+v, want %+v", s, got, want)
			}
		})
	}
}

func TestStringFormat(t *testing.T) {
	got := Invite{Channel: "#devs", Secret: "abc"}.String()
	if want := "meshirc://join/devs?k=abc"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	// Leading '#' is optional on input.
	if got := (Invite{Channel: "devs"}).String(); got != "meshirc://join/devs" {
		t.Fatalf("got %q", got)
	}
}

func TestParseAccepts(t *testing.T) {
	pid := testPeerID(t)
	cases := []struct {
		in   string
		want Invite
	}{
		{"meshirc://join/devs", Invite{Channel: "#devs"}},
		{"MESHIRC://join/devs", Invite{Channel: "#devs"}},
		{"  meshirc://join/devs?k=x  ", Invite{Channel: "#devs", Secret: "x"}},
		{"meshirc://join/%23devs", Invite{Channel: "##devs"}},
		{"meshirc://join/%D0%BA%D0%B0%D0%BD%D0%B0%D0%BB", Invite{Channel: "#канал"}},
		{"meshirc://join/devs?p=" + pid + "&k=s", Invite{Channel: "#devs", Secret: "s", Inviter: pid}},
		{"meshirc://join/devs?k=s&extra=1", Invite{Channel: "#devs", Secret: "s"}},
	}
	for _, c := range cases {
		got, err := Parse(c.in)
		if err != nil {
			t.Errorf("Parse(%q): %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("Parse(%q) = %+v, want %+v", c.in, got, c.want)
		}
	}
}

func TestParseRejects(t *testing.T) {
	cases := map[string]string{
		"empty string":     "",
		"bad scheme":       "irc://join/devs",
		"http scheme":      "https://join/devs",
		"no scheme":        "join/devs",
		"bad host":         "meshirc://part/devs",
		"host with port":   "meshirc://join:80/devs",
		"userinfo":         "meshirc://u@join/devs",
		"opaque":           "meshirc:join/devs",
		"empty channel":    "meshirc://join/",
		"no path":          "meshirc://join",
		"space":            "meshirc://join/my%20chan",
		"tab":              "meshirc://join/my%09chan",
		"nbsp":             "meshirc://join/my%C2%A0chan",
		"comma":            "meshirc://join/a,b",
		"control char":     "meshirc://join/a%00b",
		"del char":         "meshirc://join/a%7Fb",
		"invalid utf8":     "meshirc://join/a%FFb",
		"too long":         "meshirc://join/" + strings.Repeat("x", 64),
		"too long unicode": "meshirc://join/" + strings.Repeat("я", 32),
		"bad escape":       "meshirc://join/a%zz",
		"bad peer id":      "meshirc://join/devs?p=notapeerid",
		"bad peer id b58":  "meshirc://join/devs?p=12D3KooWxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx",
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			if got, err := Parse(in); err == nil {
				t.Fatalf("Parse(%q) = %+v, want error", in, got)
			}
		})
	}
}

func TestSealed(t *testing.T) {
	pid := testPeerID(t)
	in := Invite{Channel: "#devs", Sealed: "YWdlLWVuY3J5cHRpb24_b3JnL3Yx-abc", Inviter: pid}
	s := in.String()
	if !strings.Contains(s, "e=YWdlLWVuY3J5cHRpb24_b3JnL3Yx-abc") || strings.Contains(s, "k=") {
		t.Fatalf("String = %s", s)
	}
	got, err := Parse(s)
	if err != nil || got != in {
		t.Fatalf("Parse = %+v, %v", got, err)
	}
	if _, err := Parse("meshirc://join/devs?k=abc&e=def"); err == nil {
		t.Fatal("link with both k and e accepted")
	}
	got, err = Parse("meshirc://join/devs?e=def")
	if err != nil || got.Sealed != "def" || got.Secret != "" {
		t.Fatalf("Parse e-only = %+v, %v", got, err)
	}
}

func TestValidChannel(t *testing.T) {
	for ch, ok := range map[string]bool{
		"#ok": true, "#": false, "ok": false, "#a b": false, "#a,b": false,
		"#" + strings.Repeat("x", 63): true, "#" + strings.Repeat("x", 64): false,
	} {
		if err := ValidChannel(ch); (err == nil) != ok {
			t.Errorf("ValidChannel(%q) = %v", ch, err)
		}
	}
}
