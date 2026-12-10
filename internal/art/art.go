// Package art is the /art collection: text files sent as blocks
// (model.KindBlock). Arts come from a built-in set (stock/*.txt, embedded)
// and from a folder of the user's own, <config>/meshirc/art/<name>.txt;
// an own file overrides the built-in one of the same name.
//
// A file is plain text. Before sending, Expand fills in placeholders:
// {me} is the sender's nick, {1}, {2}, … the arguments of the command,
// {{ and }} are literal braces. Anything else in braces stays as it is.
package art

import (
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

//go:embed stock/*.txt
var stock embed.FS

const (
	ext = ".txt"
	// MaxFileSize caps what Load reads; a block is far smaller anyway.
	MaxFileSize = 64 << 10
)

var nameRe = regexp.MustCompile(`^[a-z0-9_-]{1,64}$`)

// ValidName reports whether name is a valid art name: 1-64 characters of
// [a-z0-9_-]. Nothing else can reach the file system, so names cannot
// climb out of the art folder.
func ValidName(name string) bool { return nameRe.MatchString(name) }

// DefaultDir is the user's art folder: <os.UserConfigDir()>/meshirc/art
// ($XDG_CONFIG_HOME or ~/.config on Linux, ~/Library/Application Support on
// macOS, %AppData% on Windows).
func DefaultDir() (string, error) {
	d, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "meshirc", "art"), nil
}

// Entry is one art in the collection.
type Entry struct {
	Name string
	// Path is the user's file; "" for a built-in art.
	Path string
	// Overrides: a user file that hides the built-in art of the same name.
	Overrides bool
}

// Builtin reports whether e comes from the built-in set.
func (e Entry) Builtin() bool { return e.Path == "" }

func stockNames() []string {
	ents, _ := fs.ReadDir(stock, "stock")
	var out []string
	for _, e := range ents {
		if n, ok := strings.CutSuffix(e.Name(), ext); ok && ValidName(n) {
			out = append(out, n)
		}
	}
	return out
}

// List returns the arts by name: the built-in ones and the *.txt files of
// dir with a valid name, a file overriding the built-in art of its name. A
// missing dir is not an error; another error reading it is returned along
// with the built-in arts.
func List(dir string) ([]Entry, error) {
	byName := map[string]Entry{}
	for _, n := range stockNames() {
		byName[n] = Entry{Name: n}
	}
	var err error
	if dir != "" {
		var ents []os.DirEntry
		ents, err = os.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		for _, e := range ents {
			n, ok := strings.CutSuffix(e.Name(), ext)
			if !ok || !ValidName(n) || e.IsDir() {
				continue
			}
			_, builtin := byName[n]
			byName[n] = Entry{Name: n, Path: filepath.Join(dir, e.Name()), Overrides: builtin}
		}
	}
	out := make([]Entry, 0, len(byName))
	for _, e := range byName {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, err
}

// Load returns the text of art name: the file in dir if there is one, else
// the built-in art.
func Load(dir, name string) (string, error) {
	if !ValidName(name) {
		return "", fmt.Errorf("invalid art name %q (only a-z, 0-9, _ and -)", name)
	}
	if dir != "" {
		p := filepath.Join(dir, name+ext)
		f, err := os.Open(p)
		switch {
		case err == nil:
			defer f.Close()
			if fi, err := f.Stat(); err != nil {
				return "", err
			} else if !fi.Mode().IsRegular() {
				return "", fmt.Errorf("%s is not a regular file", p)
			}
			b, err := io.ReadAll(io.LimitReader(f, MaxFileSize+1))
			if err != nil {
				return "", err
			}
			if len(b) > MaxFileSize {
				return "", fmt.Errorf("%s is too large (max %d KiB)", p, MaxFileSize>>10)
			}
			return string(b), nil
		case !errors.Is(err, fs.ErrNotExist):
			return "", err
		}
	}
	b, err := stock.ReadFile("stock/" + name + ext)
	if err != nil {
		return "", fmt.Errorf("no art %q (/art lists them)", name)
	}
	return string(b), nil
}

// Init copies the built-in arts into dir (creating it), keeping files that
// already exist. It returns the names it wrote.
func Init(dir string) ([]string, error) {
	if dir == "" {
		return nil, errors.New("no art folder")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	var wrote []string
	for _, n := range stockNames() {
		b, err := stock.ReadFile("stock/" + n + ext)
		if err != nil {
			return wrote, err
		}
		f, err := os.OpenFile(filepath.Join(dir, n+ext), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return wrote, err
		}
		_, err = f.Write(b)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return wrote, err
		}
		wrote = append(wrote, n)
	}
	return wrote, nil
}

// placeholder parses a placeholder at the start of s ("{me}", "{2}"):
// its argument number (0 for {me}) and length; ok is false for anything
// else.
func placeholder(s string) (num, n int, ok bool) {
	end := strings.IndexByte(s, '}')
	if end < 2 {
		return 0, 0, false
	}
	inner := s[1:end]
	if inner == "me" {
		return 0, end + 1, true
	}
	if inner[0] < '1' || inner[0] > '9' {
		return 0, 0, false
	}
	v, err := strconv.Atoi(inner)
	if err != nil || v > 99 {
		return 0, 0, false
	}
	return v, end + 1, true
}

// Needs returns how many arguments text takes: its highest {N}.
func Needs(text string) int {
	need := 0
	for i := 0; i < len(text); i++ {
		if strings.HasPrefix(text[i:], "{{") {
			i++
			continue
		}
		if text[i] == '{' {
			if v, n, ok := placeholder(text[i:]); ok {
				need = max(need, v)
				i += n - 1
			}
		}
	}
	return need
}

// ArgsError is returned by Expand when there are fewer arguments than
// placeholders.
type ArgsError struct{ Need, Got int }

func (e *ArgsError) Error() string {
	s := "s"
	if e.Need == 1 {
		s = ""
	}
	return fmt.Sprintf("needs %d argument%s, got %d", e.Need, s, e.Got)
}

// Expand fills in the placeholders of text: {me} with me, {N} with
// args[N-1], {{ and }} with single braces. Missing arguments are an
// *ArgsError; extra ones are ignored.
func Expand(text, me string, args []string) (string, error) {
	if need := Needs(text); need > len(args) {
		return "", &ArgsError{Need: need, Got: len(args)}
	}
	var b strings.Builder
	for i := 0; i < len(text); {
		switch {
		case strings.HasPrefix(text[i:], "{{"):
			b.WriteByte('{')
			i += 2
			continue
		case strings.HasPrefix(text[i:], "}}"):
			b.WriteByte('}')
			i += 2
			continue
		case text[i] == '{':
			if v, n, ok := placeholder(text[i:]); ok {
				if v == 0 {
					b.WriteString(me)
				} else {
					b.WriteString(args[v-1])
				}
				i += n
				continue
			}
		}
		b.WriteByte(text[i])
		i++
	}
	return b.String(), nil
}

// Usage is the command line art name takes, for hints: "/art name <1> <2>".
func Usage(name, text string) string {
	u := "/art " + name
	for i := 1; i <= Needs(text); i++ {
		u += " <" + strconv.Itoa(i) + ">"
	}
	return u
}

// NonASCII reports whether text has characters outside ASCII (some
// terminals, the Windows console among them, may show them as boxes).
func NonASCII(text string) bool {
	for i := 0; i < len(text); i++ {
		if text[i] >= 0x80 {
			return true
		}
	}
	return false
}
