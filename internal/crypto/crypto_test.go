package crypto

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
)

func mustHex(t *testing.T, s string) [KeySize]byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != KeySize {
		t.Fatalf("bad hex %q", s)
	}
	return [KeySize]byte(b)
}

// Vectors computed independently (Python hmac/hashlib RFC 5869 HKDF).
func TestDeriveChannelKeysVectors(t *testing.T) {
	cases := []struct {
		name, secret    string
		topic, rdv      string
		msgHex, fileHex string
	}{
		{
			name: "#devs", secret: "",
			topic:   "meshirc/v1/042c175be98a813dcb468fd95bf2acc2",
			rdv:     "meshirc/v1/rdv/c566a1b2fe7087f82dd86534a06a3ed5", // day 20432
			msgHex:  "58ffda719e31a010746852265460ba33b71ff8ad825273602f01c06c02a94605",
			fileHex: "f73ab06018ea76996980054dc0befdbb566cffefa3946450ae3862e8f3c73feb",
		},
		{
			name: "#DeVs", secret: "hunter2",
			topic:   "meshirc/v1/625e63f28f687dffa5d76175dbc0322f",
			rdv:     "meshirc/v1/rdv/8c086f421541264da6f0c7409b4589d3", // day 20432
			msgHex:  "19efc073588de5ed550ece5520c16bc793fae4267d6ea15aa554fa7d74f0e8af",
			fileHex: "a0428865d6e1ffb7f8a2afcd966cefa09c2247a6c63d94145761407af02420c8",
		},
	}
	for _, c := range cases {
		k := DeriveChannelKeys(c.name, c.secret)
		if k.Topic != c.topic {
			t.Errorf("%s/%q topic = %s, want %s", c.name, c.secret, k.Topic, c.topic)
		}
		if r := k.RendezvousDay(20432); r != c.rdv {
			t.Errorf("%s/%q rdv = %s, want %s", c.name, c.secret, r, c.rdv)
		}
		if k.MsgKey != mustHex(t, c.msgHex) {
			t.Errorf("%s/%q msg key mismatch", c.name, c.secret)
		}
		if k.FileKey != mustHex(t, c.fileHex) {
			t.Errorf("%s/%q file key mismatch", c.name, c.secret)
		}
	}
}

func TestDeriveChannelKeysProperties(t *testing.T) {
	base := DeriveChannelKeys("#devs", "s")
	if base != DeriveChannelKeys("#devs", "s") {
		t.Fatal("derivation is not deterministic")
	}
	cases := []struct {
		desc         string
		name, secret string
		same         bool
	}{
		{"case-insensitive name", "#DEVS", "s", true},
		{"different name", "#ops", "s", false},
		{"different secret", "#devs", "t", false},
		{"secret is case-sensitive", "#devs", "S", false},
		{"public vs secret", "#devs", "", false},
		{"no leading hash", "devs", "s", false},
	}
	for _, c := range cases {
		k := DeriveChannelKeys(c.name, c.secret)
		all := k == base
		if all != c.same {
			t.Errorf("%s: equal=%v, want %v", c.desc, all, c.same)
		}
		if !c.same && (k.Topic == base.Topic || k.RendezvousDay(1) == base.RendezvousDay(1) ||
			k.MsgKey == base.MsgKey || k.FileKey == base.FileKey) {
			t.Errorf("%s: some component collides: %+v vs %+v", c.desc, k, base)
		}
	}
	// Public channel keyed by name: "#devs" public == "#Devs" public.
	if DeriveChannelKeys("#devs", "") != DeriveChannelKeys("#Devs", "") {
		t.Error("public derivation is not case-insensitive")
	}
	// Documented formula: public ikm is literally "public:"+name, so that
	// string used as a secret yields the public channel's keys.
	if DeriveChannelKeys("#devs", "public:#devs") != DeriveChannelKeys("#devs", "") {
		t.Error(`public ikm is not "public:"+name`)
	}
}

func TestDeriveChannelKeysIndependent(t *testing.T) {
	k := DeriveChannelKeys("#devs", "s")
	if k.MsgKey == k.FileKey {
		t.Fatal("msg and file keys are equal")
	}
	topicHex := strings.TrimPrefix(k.Topic, "meshirc/v1/")
	rdvHex := strings.TrimPrefix(k.RendezvousDay(0), "meshirc/v1/rdv/")
	if len(topicHex) != 32 || len(rdvHex) != 32 {
		t.Fatalf("bad lengths: %q %q", k.Topic, k.RendezvousDay(0))
	}
	if topicHex == rdvHex {
		t.Fatal("topic and rendezvous are equal")
	}
	for _, key := range [][KeySize]byte{k.MsgKey, k.FileKey} {
		h := hex.EncodeToString(key[:])
		if strings.HasPrefix(h, topicHex) || strings.HasPrefix(h, rdvHex) {
			t.Fatal("public topic/rendezvous leaks a key prefix")
		}
	}
}

func TestNewSecret(t *testing.T) {
	a, b := NewSecret(), NewSecret()
	if a == b {
		t.Fatal("secrets repeat")
	}
	raw, err := base64.RawURLEncoding.DecodeString(a)
	if err != nil || len(raw) != 32 {
		t.Fatalf("bad secret %q: %v len=%d", a, err, len(raw))
	}
	if len(a) != 43 || strings.ContainsAny(a, "=+/") {
		t.Fatalf("not unpadded base64url: %q", a)
	}
}

func randKey(t *testing.T) [KeySize]byte {
	t.Helper()
	var k [KeySize]byte
	if _, err := rand.Read(k[:]); err != nil {
		t.Fatal(err)
	}
	return k
}

func TestSealOpen(t *testing.T) {
	key := randKey(t)
	cases := []struct {
		name   string
		pt, ad []byte
	}{
		{"empty", nil, nil},
		{"short", []byte("hi"), []byte("ad")},
		{"no ad", []byte("hello world"), nil},
		{"large", bytes.Repeat([]byte{0xAB}, 100000), []byte("x")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sealed, err := Seal(key, c.pt, c.ad)
			if err != nil {
				t.Fatal(err)
			}
			if len(sealed) != 24+len(c.pt)+16 {
				t.Fatalf("len = %d", len(sealed))
			}
			got, err := Open(key, sealed, c.ad)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, c.pt) {
				t.Fatal("roundtrip mismatch")
			}
		})
	}
	s1, _ := Seal(key, []byte("same"), nil)
	s2, _ := Seal(key, []byte("same"), nil)
	if bytes.Equal(s1, s2) {
		t.Fatal("nonce reuse: identical ciphertexts")
	}
}

func TestOpenFailures(t *testing.T) {
	key := randKey(t)
	pt, ad := []byte("secret message"), []byte("header")
	sealed, err := Seal(key, pt, ad)
	if err != nil {
		t.Fatal(err)
	}
	flip := func(i int) []byte {
		b := bytes.Clone(sealed)
		b[i] ^= 0x01
		return b
	}
	cases := []struct {
		name   string
		key    [KeySize]byte
		sealed []byte
		ad     []byte
	}{
		{"wrong key", randKey(t), sealed, ad},
		{"wrong ad", key, sealed, []byte("Header")},
		{"missing ad", key, sealed, nil},
		{"flipped nonce", key, flip(0), ad},
		{"flipped ciphertext", key, flip(24), ad},
		{"flipped tag", key, flip(len(sealed) - 1), ad},
		{"truncated", key, sealed[:len(sealed)-1], ad},
		{"too short", key, sealed[:30], ad},
		{"empty", key, nil, ad},
		{"extended", key, append(bytes.Clone(sealed), 0), ad},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got, err := Open(c.key, c.sealed, c.ad); err == nil {
				t.Fatalf("Open succeeded: %q", got)
			} else if !errors.Is(err, ErrOpen) {
				t.Fatalf("err = %v, want ErrOpen", err)
			}
		})
	}
}

const chunk = 64 * 1024

func encryptAll(t *testing.T, key [KeySize]byte, pt []byte) []byte {
	t.Helper()
	r, err := NewEncryptReader(key, bytes.NewReader(pt))
	if err != nil {
		t.Fatal(err)
	}
	ct, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return ct
}

func decryptAll(key [KeySize]byte, ct []byte) ([]byte, error) {
	r, err := NewDecryptReader(key, bytes.NewReader(ct))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}

func randBytes(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestFileRoundTrip(t *testing.T) {
	key := randKey(t)
	for _, n := range []int{0, 1, chunk - 1, chunk, chunk + 1, 1<<20 + 17} {
		pt := randBytes(t, n)
		ct := encryptAll(t, key, pt)
		if !bytes.HasPrefix(ct, []byte("age-encryption.org/v1\n-> meshirc-psk\n")) {
			t.Fatalf("n=%d: not an age header: %q", n, ct[:min(len(ct), 64)])
		}
		got, err := decryptAll(key, ct)
		if err != nil {
			t.Fatalf("n=%d: %v", n, err)
		}
		if !bytes.Equal(got, pt) {
			t.Fatalf("n=%d: roundtrip mismatch", n)
		}
	}
}

// payloadStart returns the length of the age header ("---" MAC line included)
// plus the 16-byte payload nonce, i.e. where the STREAM chunks begin.
func payloadStart(t *testing.T, ct []byte) int {
	t.Helper()
	i := bytes.Index(ct, []byte("\n---"))
	if i < 0 {
		t.Fatal("no MAC line")
	}
	j := bytes.IndexByte(ct[i+1:], '\n')
	return i + 1 + j + 1 + 16
}

func TestFileWrongKey(t *testing.T) {
	ct := encryptAll(t, randKey(t), []byte("hello"))
	_, err := NewDecryptReader(randKey(t), bytes.NewReader(ct))
	var nim *age.NoIdentityMatchError
	if !errors.As(err, &nim) {
		t.Fatalf("err = %v, want *age.NoIdentityMatchError", err)
	}
}

func TestFileTamperAndTruncate(t *testing.T) {
	key := randKey(t)
	pt := randBytes(t, 2*chunk+100) // three chunks
	ct := encryptAll(t, key, pt)
	ps := payloadStart(t, ct)

	flip := func(i int) []byte {
		b := bytes.Clone(ct)
		b[i] ^= 0x01
		return b
	}
	cases := []struct {
		name string
		ct   []byte
	}{
		{"flip first payload byte", flip(ps)},
		{"flip middle payload byte", flip(ps + chunk + 10)},
		{"flip last byte", flip(len(ct) - 1)},
		{"flip payload nonce", flip(ps - 1)},
		{"flip header stanza body", flip(len("age-encryption.org/v1\n-> meshirc-psk\n") + 3)},
		{"flip header MAC", flip(ps - 16 - 2)},
		{"truncate one byte", ct[:len(ct)-1]},
		{"truncate last chunk", ct[:ps+2*(chunk+16)]},
		{"truncate mid chunk", ct[:ps+chunk/2]},
		{"truncate to header", ct[:ps]},
		{"truncate inside header", ct[:20]},
		{"empty", nil},
		{"trailing garbage", append(bytes.Clone(ct), 0)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := decryptAll(key, c.ct)
			if err == nil {
				t.Fatalf("decryption succeeded (%d bytes)", len(got))
			}
		})
	}
}

func TestPSKCannotMixRecipients(t *testing.T) {
	x, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := age.Encrypt(io.Discard, PSKRecipient{Key: randKey(t)}, x.Recipient()); err == nil {
		t.Fatal("age.Encrypt mixed meshirc-psk with x25519")
	}
	if _, err := age.Encrypt(io.Discard, PSKRecipient{Key: randKey(t)}, PSKRecipient{Key: randKey(t)}); err == nil {
		t.Fatal("age.Encrypt allowed two meshirc-psk recipients")
	}
}

func TestPSKIdentityStanzas(t *testing.T) {
	key := randKey(t)
	good, err := PSKRecipient{Key: key}.Wrap(make([]byte, 16))
	if err != nil {
		t.Fatal(err)
	}
	other := &age.Stanza{Type: "X25519", Args: []string{"abc"}, Body: make([]byte, 32)}

	// Foreign-only header: not ours, must be ErrIncorrectIdentity.
	if _, err := (PSKIdentity{Key: key}).Unwrap([]*age.Stanza{other}); !errors.Is(err, age.ErrIncorrectIdentity) {
		t.Fatalf("foreign stanza: err = %v", err)
	}
	// Wrong key: ErrIncorrectIdentity too.
	if _, err := (PSKIdentity{Key: randKey(t)}).Unwrap(good); !errors.Is(err, age.ErrIncorrectIdentity) {
		t.Fatalf("wrong key: err = %v", err)
	}
	// Mixed header: fatal, not ErrIncorrectIdentity.
	if _, err := (PSKIdentity{Key: key}).Unwrap([]*age.Stanza{good[0], other}); err == nil || errors.Is(err, age.ErrIncorrectIdentity) {
		t.Fatalf("mixed: err = %v", err)
	}
	// Args present: fatal.
	bad := *good[0]
	bad.Args = []string{"x"}
	if _, err := (PSKIdentity{Key: key}).Unwrap([]*age.Stanza{&bad}); err == nil || errors.Is(err, age.ErrIncorrectIdentity) {
		t.Fatalf("args: err = %v", err)
	}
	// Good.
	fk, err := PSKIdentity{Key: key}.Unwrap(good)
	if err != nil || !bytes.Equal(fk, make([]byte, 16)) {
		t.Fatalf("good: %x %v", fk, err)
	}

	// A real x25519 age file is rejected with NoIdentityMatchError.
	var buf bytes.Buffer
	x, _ := age.GenerateX25519Identity()
	w, err := age.Encrypt(&buf, x.Recipient())
	if err != nil {
		t.Fatal(err)
	}
	w.Write([]byte("hi"))
	w.Close()
	_, err = NewDecryptReader(key, &buf)
	var nim *age.NoIdentityMatchError
	if !errors.As(err, &nim) {
		t.Fatalf("x25519 file: err = %v", err)
	}
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

func TestEncryptReaderSourceError(t *testing.T) {
	boom := errors.New("boom")
	r, err := NewEncryptReader(randKey(t), io.MultiReader(bytes.NewReader(make([]byte, 100)), errReader{boom}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(r); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
}

func TestRdvDay(t *testing.T) {
	cases := []struct {
		t    time.Time
		want int64
	}{
		{time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC), 0},
		{time.Date(1969, 12, 31, 23, 59, 59, 0, time.UTC), -1},
		{time.Date(1969, 12, 31, 0, 0, 0, 0, time.UTC), -1},
		{time.Date(1969, 12, 30, 23, 59, 59, 0, time.UTC), -2},
		{time.Date(2025, 12, 10, 0, 0, 0, 0, time.UTC), 20432},
		{time.Date(2025, 12, 10, 23, 59, 59, 999999999, time.UTC), 20432},
		{time.Date(2025, 12, 11, 0, 0, 0, 0, time.UTC), 20433},
		// the day is UTC, whatever the local zone
		{time.Date(2025, 12, 11, 0, 30, 0, 0, time.FixedZone("CET", 3600)), 20432},
		{time.Date(2025, 12, 10, 20, 0, 0, 0, time.FixedZone("EST", -5*3600)), 20433},
	}
	for _, c := range cases {
		if got := RdvDay(c.t); got != c.want {
			t.Errorf("RdvDay(%v) = %d, want %d", c.t, got, c.want)
		}
	}
}

func TestRendezvousRotation(t *testing.T) {
	k := DeriveChannelKeys("#devs", "s")
	before := time.Date(2025, 12, 10, 23, 59, 59, 0, time.UTC)
	after := before.Add(2 * time.Second)

	a, b := k.Rendezvous(before), k.Rendezvous(after)
	if len(a) != 2 || len(b) != 2 {
		t.Fatalf("want current and previous day: %v %v", a, b)
	}
	if a[0] != k.RendezvousDay(20432) || a[1] != k.RendezvousDay(20431) {
		t.Fatalf("before midnight: %v", a)
	}
	// After midnight yesterday's current namespace is still looked up, so
	// peers on both sides of the boundary meet.
	if b[0] != k.RendezvousDay(20433) || b[1] != a[0] {
		t.Fatalf("after midnight: %v (before: %v)", b, a)
	}
	// Deterministic: same keys and time, same namespaces.
	if c := DeriveChannelKeys("#DEVS", "s").Rendezvous(before); c[0] != a[0] || c[1] != a[1] {
		t.Fatal("not deterministic")
	}
	// Unlinkable across days and channels, and never equal to the topic.
	seen := map[string]bool{}
	for _, kk := range []ChannelKeys{k, DeriveChannelKeys("#devs", "t"), DeriveChannelKeys("#ops", "s"), DeriveChannelKeys("#devs", "")} {
		for d := int64(20000); d < 20010; d++ {
			ns := kk.RendezvousDay(d)
			if !strings.HasPrefix(ns, "meshirc/v1/rdv/") || len(ns) != len("meshirc/v1/rdv/")+32 {
				t.Fatalf("bad namespace %q", ns)
			}
			if seen[ns] || ns == "meshirc/v1/rdv/"+strings.TrimPrefix(kk.Topic, "meshirc/v1/") {
				t.Fatalf("namespace collision %q", ns)
			}
			seen[ns] = true
		}
	}
}
