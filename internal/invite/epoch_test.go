package invite

import (
	"strings"
	"testing"
)

func TestEpochRoundTrip(t *testing.T) {
	in := Invite{Channel: "#dev", Secret: "base", Epoch: 3, EpochKey: "key3"}
	s := in.String()
	if !strings.Contains(s, "n=3") || !strings.Contains(s, "x=key3") {
		t.Fatalf("link %s", s)
	}
	out, err := Parse(s)
	if err != nil || out != in {
		t.Fatalf("parse: %+v %v", out, err)
	}
	for _, bad := range []string{
		"meshirc://join/dev?k=base&n=3",         // no x
		"meshirc://join/dev?k=base&x=key",       // no n
		"meshirc://join/dev?k=base&n=0&x=key",   // epoch 0
		"meshirc://join/dev?k=base&n=zz&x=key",  // not a number
		"meshirc://join/dev?e=sealed&n=1&x=key", // epoch belongs inside e
		"meshirc://join/dev?n=1&x=key",          // no channel secret
	} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestJoinSecret(t *testing.T) {
	if s := JoinSecret("base", 0, ""); s != "base" {
		t.Fatal(s)
	}
	sec, ep, key, err := ParseJoinSecret(JoinSecret("base", 7, "k7"))
	if err != nil || sec != "base" || ep != 7 || key != "k7" {
		t.Fatalf("%q %d %q %v", sec, ep, key, err)
	}
	sec, ep, _, err = ParseJoinSecret("plain")
	if err != nil || sec != "plain" || ep != 0 {
		t.Fatal(err)
	}
	for _, bad := range []string{"a\nb", "a\n0\nk", "a\n1\n", "\n1\nk", "a\nx\nk"} {
		if _, _, _, err := ParseJoinSecret(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
