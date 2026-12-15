package keys

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadOrCreatePersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "age.key")
	a, err := LoadOrCreate(path)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode().Perm())
	}
	data, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(data), "AGE-SECRET-KEY-1") {
		t.Fatalf("file content %q", data)
	}
	b, err := LoadOrCreate(path)
	if err != nil {
		t.Fatal(err)
	}
	if a.Recipient() != b.Recipient() {
		t.Fatal("identity changed on reload")
	}
	if !strings.HasPrefix(a.Recipient(), "age1") || !ValidRecipient(a.Recipient()) {
		t.Fatalf("bad recipient %q", a.Recipient())
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Fatalf("leftover temp files: %v", entries)
	}
}

func TestLoadCorrupt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "age.key")
	if err := os.WriteFile(path, []byte("garbage\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreate(path); err == nil {
		t.Fatal("expected error for corrupt key file")
	}
	if err := os.WriteFile(path, []byte("# comment\n\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreate(path); err == nil {
		t.Fatal("expected error for empty key file")
	}
}

func TestSealOpen(t *testing.T) {
	dir := t.TempDir()
	alice, _ := LoadOrCreate(filepath.Join(dir, "a"))
	bob, _ := LoadOrCreate(filepath.Join(dir, "b"))
	secret := "s3cr3t-_AbC/+="
	sealed, err := SealSecret(alice.Recipient(), secret)
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(sealed, "+/=") {
		t.Fatalf("not base64url-nopad: %s", sealed)
	}
	got, err := alice.OpenSecret(sealed)
	if err != nil || got != secret {
		t.Fatalf("OpenSecret = %q, %v", got, err)
	}
	if _, err := bob.OpenSecret(sealed); err == nil {
		t.Fatal("bob opened alice's secret")
	}
	if _, err := alice.OpenSecret(sealed[:len(sealed)-4]); err == nil {
		t.Fatal("truncated sealed secret opened")
	}
	if _, err := alice.OpenSecret("!!!"); err == nil {
		t.Fatal("bad base64 accepted")
	}
	if _, err := SealSecret("age1bogus", secret); err == nil {
		t.Fatal("bogus recipient accepted")
	}
	// Two seals of the same secret differ (fresh ephemeral key).
	s2, _ := SealSecret(alice.Recipient(), secret)
	if s2 == sealed {
		t.Fatal("seal is deterministic")
	}
}

func TestValidRecipient(t *testing.T) {
	id, _ := LoadOrCreate(filepath.Join(t.TempDir(), "k"))
	for s, want := range map[string]bool{
		id.Recipient():         true,
		"":                     false,
		"age1":                 false,
		"AGE-SECRET-KEY-1ABC":  false,
		id.Recipient() + "x":   false,
		strings.ToUpper("age"): false,
	} {
		if got := ValidRecipient(s); got != want {
			t.Errorf("ValidRecipient(%q) = %v", s, got)
		}
	}
}
