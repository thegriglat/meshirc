package chat

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidNick(t *testing.T) {
	for nick, ok := range map[string]bool{
		"alice": true, "Алиса": true, "a": true, strings.Repeat("я", 32): true,
		"": false, "a b": false, "a\tb": false, "a\x00": false, "a·b": false,
		strings.Repeat("x", 33): false, "\xff": false,
	} {
		if err := ValidNick(nick); (err == nil) != ok {
			t.Errorf("ValidNick(%q) = %v", nick, err)
		}
	}
}

func TestCleanNick(t *testing.T) {
	for in, want := range map[string]string{
		"bob": "bob", "": "anon", "a b": "a_b", "x·y": "x_y",
		strings.Repeat("z", 40): strings.Repeat("z", 32), "\xff": "anon",
	} {
		if got := cleanNick(in); got != want {
			t.Errorf("cleanNick(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalizeChannel(t *testing.T) {
	for in, want := range map[string]string{"#a": "#a", "a": "#a", " #Dev ": "#Dev"} {
		if got, err := normalizeChannel(in); err != nil || got != want {
			t.Errorf("normalizeChannel(%q) = %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "#", "#a b", "#a,b", "#" + strings.Repeat("x", 64)} {
		if _, err := normalizeChannel(in); err == nil {
			t.Errorf("normalizeChannel(%q) accepted", in)
		}
	}
}

func TestSanitizeFileName(t *testing.T) {
	for in, want := range map[string]string{
		"report.pdf":        "report.pdf",
		"../../etc/passwd":  "passwd",
		`..\..\win.ini`:     "win.ini",
		"/abs/path/x.txt":   "x.txt",
		"..":                "file",
		".":                 "file",
		"":                  "file",
		"a/":                "file",
		"bad\x00name\n.txt": "bad_name_.txt",
		`what?<>:"|*.txt`:   "what_______.txt",
		"trailing. ":        "trailing",
		".bashrc":           ".bashrc",
	} {
		if got := sanitizeFileName(in); got != want {
			t.Errorf("sanitizeFileName(%q) = %q, want %q", in, got, want)
		}
	}
	long := sanitizeFileName(strings.Repeat("я", 300))
	if len(long) > maxFileNameLen || !strings.HasPrefix(long, "я") {
		t.Errorf("long name: %d bytes", len(long))
	}
}

func TestPlaceFile(t *testing.T) {
	dir := t.TempDir()
	put := func(name string) string {
		tmp := filepath.Join(dir, ".tmp")
		if err := os.WriteFile(tmp, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		p, err := placeFile(tmp, dir, name)
		if err != nil {
			t.Fatal(err)
		}
		os.Remove(tmp)
		return filepath.Base(p)
	}
	for _, want := range []string{"a.txt", "a (1).txt", "a (2).txt"} {
		if got := put("a.txt"); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	if got := put(".rc"); got != ".rc" {
		t.Fatal(got)
	}
	if got := put(".rc"); got != ".rc (1)" {
		t.Fatal(got)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != "a.txt" {
		t.Fatal("first file overwritten")
	}
}

func TestEnvelopeJSON(t *testing.T) {
	b, _ := json.Marshal(envelope{T: envEntry, B: []byte{1, 2, 3}})
	if string(b) != `{"t":"entry","b":"AQID"}` {
		t.Fatal(string(b))
	}
	b, _ = json.Marshal(envelope{T: envHeads, H: []string{"x", "y"}})
	if string(b) != `{"t":"heads","h":["x","y"]}` {
		t.Fatal(string(b))
	}
}

func TestHumanSize(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 1023: "1023 B", 1024: "1.0 KiB", 50 << 20: "50.0 MiB"} {
		if got := humanSize(n); got != want {
			t.Errorf("humanSize(%d) = %q", n, got)
		}
	}
}

// sec turns a test label into a valid generated-format channel secret
// (crypto.CheckSecret), the same for the same label.
func sec(label string) string {
	h := sha256.Sum256([]byte("test secret " + label))
	return base64.RawURLEncoding.EncodeToString(h[:])
}
