package art

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func names(es []Entry) []string {
	var out []string
	for _, e := range es {
		out = append(out, e.Name)
	}
	return out
}

func find(es []Entry, name string) (Entry, bool) {
	for _, e := range es {
		if e.Name == name {
			return e, true
		}
	}
	return Entry{}, false
}

func TestListBuiltin(t *testing.T) {
	es, err := List(filepath.Join(t.TempDir(), "missing"))
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"hello", "slap"} {
		e, ok := find(es, n)
		if !ok || !e.Builtin() {
			t.Fatalf("built-in %s missing: %v", n, names(es))
		}
	}
	if !slices.IsSorted(names(es)) {
		t.Fatalf("not sorted: %v", names(es))
	}
}

func TestOverrideAndOwn(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("slap.txt", "{me} pokes {1}\n")
	write("cat.txt", "=^.^=\n")
	write("Bad Name.txt", "x")
	write("notes.md", "x")
	if err := os.Mkdir(filepath.Join(dir, "dir.txt"), 0o755); err != nil {
		t.Fatal(err)
	}
	es, err := List(dir)
	if err != nil {
		t.Fatal(err)
	}
	if e, _ := find(es, "slap"); e.Builtin() || !e.Overrides || e.Path != filepath.Join(dir, "slap.txt") {
		t.Fatalf("slap: %+v", e)
	}
	if e, ok := find(es, "cat"); !ok || e.Builtin() || e.Overrides {
		t.Fatalf("cat: %+v", e)
	}
	for _, n := range []string{"Bad Name", "notes", "dir"} {
		if _, ok := find(es, n); ok {
			t.Errorf("%s listed", n)
		}
	}
	if s, err := Load(dir, "slap"); err != nil || s != "{me} pokes {1}\n" {
		t.Fatalf("Load slap = %q, %v", s, err)
	}
	if s, err := Load(dir, "hello"); err != nil || !strings.Contains(s, "{1}") {
		t.Fatalf("Load hello (built-in) = %q, %v", s, err)
	}
	if _, err := Load(dir, "dir"); err == nil {
		t.Fatal("a directory loaded")
	}
	if _, err := Load(dir, "nope"); err == nil || !strings.Contains(err.Error(), "no art") {
		t.Fatalf("missing: %v", err)
	}
	write("big.txt", strings.Repeat("x", MaxFileSize+1))
	if _, err := Load(dir, "big"); err == nil {
		t.Fatal("oversized file loaded")
	}
}

func TestTraversal(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "art")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "secret.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"../secret", "..", "a/b", `a\b`, "/etc/passwd", "", "Hello", "x.txt", strings.Repeat("a", 65)} {
		if ValidName(n) {
			t.Errorf("ValidName(%q)", n)
		}
		if s, err := Load(dir, n); err == nil {
			t.Errorf("Load(%q) = %q", n, s)
		}
	}
	for _, n := range []string{"a", "my-art_2", strings.Repeat("z", 64)} {
		if !ValidName(n) {
			t.Errorf("!ValidName(%q)", n)
		}
	}
}

func TestExpand(t *testing.T) {
	for _, c := range []struct {
		text string
		args []string
		want string
	}{
		{"{me} slaps {1}", []string{"bob"}, "me slaps bob"},
		{"{2}{1}{2}", []string{"a", "b"}, "bab"},
		{"{{me}} {{1}}", nil, "{me} {1}"},
		{"{x} {} {0} { me} {1", nil, "{x} {} {0} { me} {1"},
		{"}} {{ }", nil, "} { }"},
		{"no args", []string{"extra"}, "no args"},
		{"привет {1}", []string{"мир"}, "привет мир"},
		{"{10}", []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "ten"}, "ten"},
	} {
		got, err := Expand(c.text, "me", c.args)
		if err != nil || got != c.want {
			t.Errorf("Expand(%q, %q) = %q, %v; want %q", c.text, c.args, got, err, c.want)
		}
	}
	_, err := Expand("{1} and {3}", "me", []string{"a"})
	var ae *ArgsError
	if !errors.As(err, &ae) || ae.Need != 3 || ae.Got != 1 || !strings.Contains(err.Error(), "needs 3 arguments, got 1") {
		t.Fatalf("missing args: %v", err)
	}
	if u := Usage("x", "{2} {me}"); u != "/art x <1> <2>" {
		t.Fatal(u)
	}
	if Needs("{{2}}") != 0 || Needs("{me}") != 0 || Needs("a{4}") != 4 {
		t.Fatal("Needs")
	}
}

func TestInit(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "meshirc", "art")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "slap.txt"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	wrote, err := Init(dir)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(wrote, "slap") || !slices.Contains(wrote, "hello") {
		t.Fatalf("wrote %v", wrote)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "slap.txt")); string(b) != "mine" {
		t.Fatal("existing file overwritten")
	}
	again, err := Init(dir)
	if err != nil || len(again) != 0 {
		t.Fatalf("second Init wrote %v, %v", again, err)
	}
}

func TestNonASCII(t *testing.T) {
	if NonASCII("plain (o.o)") || !NonASCII("box ┌─┐") {
		t.Fatal("NonASCII")
	}
}

func TestDefaultDir(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/tmp/cfg")
	t.Setenv("HOME", "/tmp/home")
	t.Setenv("AppData", `C:\Users\x\AppData\Roaming`)
	d, err := DefaultDir()
	if err != nil || filepath.Base(d) != "art" || filepath.Base(filepath.Dir(d)) != "meshirc" {
		t.Fatalf("DefaultDir = %q, %v", d, err)
	}
}
