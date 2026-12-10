package tui

import (
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxDropLen   = 32 << 10 // longer input is never taken for dropped paths
	maxDropFiles = 64
	maxPathCands = 500 // Tab completion: entries considered per directory
)

// word is one shell-like word of an input line.
type word struct {
	start int    // byte offset of the word in the input
	val   string // unquoted, unescaped value
	quote byte   // the quote still open at the end of input (0: none)
}

// escapable lists what a backslash quotes outside quotes. Letters, digits
// and path punctuation are not in it, so Windows paths (C:\Users\x) keep
// their backslashes while "my\ file" and macOS-escaped drops work.
const escapable = " \t'\"\\()[]{}&;$!#*?<>|`~=,^@%+"

// quoteChars are what completion escapes (or quotes, on Windows) in an
// inserted path: whitespace, quotes and shell syntax.
const quoteChars = " \t'\"\\()[]{}&;$!#*?<>|`"

// scanWords splits s into words the way terminals quote dropped paths:
// whitespace separates; '...' and "..." quote (an unclosed quote runs to
// the end); with escapes, a backslash quotes the next character if it is
// in escapable (inside "..." only '"' and '\'). open reports that s ends
// inside a word.
func scanWords(s string, escapes bool) (words []word, open bool) {
	var cur strings.Builder
	var q byte
	start := 0
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		switch {
		case q != 0:
			switch {
			case r == rune(q):
				q = 0
			case escapes && q == '"' && r == '\\' && i+n < len(s) && (s[i+n] == '"' || s[i+n] == '\\'):
				cur.WriteByte(s[i+n])
				n++
			default:
				cur.WriteRune(r)
			}
		case unicode.IsSpace(r):
			if open {
				words = append(words, word{start: start, val: cur.String()})
				cur.Reset()
				open = false
			}
		default:
			if !open {
				open, start = true, i
			}
			switch {
			case r == '\'' || r == '"':
				q = byte(r)
			case escapes && r == '\\' && i+n < len(s) && strings.IndexByte(escapable, s[i+n]) >= 0:
				cur.WriteByte(s[i+n])
				n++
			default:
				cur.WriteRune(r)
			}
		}
		i += n
	}
	if open {
		words = append(words, word{start: start, val: cur.String(), quote: q})
	}
	return words, open
}

// localPath turns a dropped token into a local path: file:// URIs are
// decoded, a leading ~/ is expanded. "" if it cannot be a local path.
func localPath(tok string) string {
	if len(tok) >= 7 && strings.EqualFold(tok[:7], "file://") {
		u, err := url.Parse(tok)
		if err != nil || (u.Host != "" && !strings.EqualFold(u.Host, "localhost")) {
			return ""
		}
		p := u.Path
		if len(p) >= 3 && p[0] == '/' && p[2] == ':' { // file:///C:/x
			p = p[1:]
		}
		return filepath.FromSlash(p)
	}
	return expandHome(tok)
}

func isRegularFile(p string) bool {
	if p == "" {
		return false
	}
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

// droppedFiles recognises input that is entirely one or more paths of
// existing regular files, as terminals insert them on drag-and-drop: bare,
// in quotes, with backslash-escaped spaces, as file:// URIs, several
// separated by spaces or newlines. It returns the paths, or nil when s is
// anything else (then it is ordinary text).
func droppedFiles(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > maxDropLen {
		return nil
	}
	// the whole input as one path ("my file.pdf" unquoted, a path with a
	// quote character in it, ...)
	whole := s
	if n := len(whole); n >= 2 && (whole[0] == '"' || whole[0] == '\'') && whole[n-1] == whole[0] {
		whole = whole[1 : n-1]
	}
	if p := localPath(whole); isRegularFile(p) {
		return []string{p}
	}
	for _, escapes := range []bool{true, false} {
		if paths := allFiles(s, escapes); paths != nil {
			return paths
		}
	}
	return nil
}

func allFiles(s string, escapes bool) []string {
	words, _ := scanWords(s, escapes)
	if len(words) == 0 || len(words) > maxDropFiles {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, w := range words {
		p := localPath(w.val)
		if !isRegularFile(p) {
			return nil
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// shareArgs parses the arguments of /share: existing files the way
// droppedFiles finds them, otherwise the shell-like words (so the error
// names the missing file).
func shareArgs(rest string) []string {
	if ps := droppedFiles(rest); ps != nil {
		return ps
	}
	words, _ := scanWords(strings.TrimSpace(rest), true)
	var out []string
	for _, w := range words {
		if p := localPath(w.val); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// --- Tab completion of paths ---

func isPathSep(c byte) bool { return c == '/' || (runtime.GOOS == "windows" && c == '\\') }

// pathEnt is a directory entry offered for a typed path.
type pathEnt struct {
	value string // dirPart + name, "/" appended for a directory
	name  string // the entry name (no "/")
	dir   bool
}

// listPathDir reads the directory of the partial path value (the part up
// to the last separator, ~ expanded; "" = the current directory) and
// returns the entries for which keep(name, base) holds, base being the
// typed name after the separator. Dot files are offered only when base
// starts with "."; at most maxPathCands entries are returned. One
// ReadDir, no recursion.
func listPathDir(value string, keep func(name, base string) bool) (base string, ents []pathEnt) {
	if value == "~" {
		return "", []pathEnt{{value: "~/", name: "~", dir: true}}
	}
	cut := -1
	for i := len(value) - 1; i >= 0; i-- {
		if isPathSep(value[i]) {
			cut = i
			break
		}
	}
	dirPart, base := value[:cut+1], value[cut+1:]
	listDir := "."
	if dirPart != "" {
		listDir = expandHome(dirPart)
	}
	entries, err := os.ReadDir(listDir)
	if err != nil {
		return base, nil
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") && !strings.HasPrefix(base, ".") {
			continue
		}
		if !keep(name, base) {
			continue
		}
		isDir := e.IsDir()
		if e.Type()&os.ModeSymlink != 0 {
			if fi, err := os.Stat(filepath.Join(listDir, name)); err == nil {
				isDir = fi.IsDir()
			}
		}
		pe := pathEnt{value: dirPart + name, name: name, dir: isDir}
		if isDir {
			pe.value += "/"
		}
		ents = append(ents, pe)
		if len(ents) >= maxPathCands {
			break
		}
	}
	return base, ents
}

// pathCompletions lists completions of the partial path value: full values
// (the typed directory part kept as typed, ~ included), directories ending
// in "/". Dot files are offered only when the typed name starts with ".".
func pathCompletions(value string) (cands []string, dirs map[string]bool) {
	fold := runtime.GOOS == "windows" || runtime.GOOS == "darwin"
	_, ents := listPathDir(value, func(name, base string) bool { return hasPrefix(name, base, fold) })
	if len(ents) == 0 {
		return nil, nil
	}
	dirs = map[string]bool{}
	for _, e := range ents {
		if e.dir {
			dirs[e.value] = true
		}
		cands = append(cands, e.value)
	}
	sort.Strings(cands)
	return cands, dirs
}

func hasPrefix(s, p string, fold bool) bool {
	if fold {
		return len(s) >= len(p) && strings.EqualFold(s[:len(p)], p)
	}
	return strings.HasPrefix(s, p)
}

// commonPrefix is the longest common prefix of ss (whole runes).
func commonPrefix(ss []string) string {
	if len(ss) == 0 {
		return ""
	}
	p := ss[0]
	for _, s := range ss[1:] {
		i := 0
		for i < len(p) && i < len(s) && p[i] == s[i] {
			i++
		}
		p = p[:i]
	}
	for len(p) > 0 && !utf8.ValidString(p) {
		p = p[:len(p)-1]
	}
	return p
}

// quoteArg renders path value v for the input line: inside the quote the
// user opened (closed when final), else as is when it needs no quoting,
// else in double quotes on Windows and with backslash escapes elsewhere
// (like a terminal's drag-and-drop). final: a complete file name, so the
// quote is closed; directories stay open for further completion.
func quoteArg(v string, quote byte, final bool) string {
	if quote == 0 && strings.ContainsAny(v, quoteChars) {
		if runtime.GOOS == "windows" {
			quote = '"'
		} else {
			var b strings.Builder
			for i := 0; i < len(v); i++ {
				if strings.IndexByte(quoteChars, v[i]) >= 0 {
					b.WriteByte('\\')
				}
				b.WriteByte(v[i])
			}
			return b.String()
		}
	}
	if quote == 0 {
		return v
	}
	if quote == '"' {
		v = strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(v)
		if runtime.GOOS == "windows" {
			v = strings.ReplaceAll(v, `\\`, `\`) // backslashes are separators there
		}
	} else {
		v = strings.ReplaceAll(v, "'", `'\''`)
	}
	out := string(quote) + v
	if final {
		out += string(quote)
	}
	return out
}

// completePath completes the path under the cursor in "/share ...". It
// reports whether the input is a /share line (then nick completion is not
// tried). One candidate is inserted whole (a file closes its quote and gets
// a space, a directory ends in "/" for the next Tab); several are first
// narrowed to their common prefix, further Tabs cycle through them.
func (m *Model) completePath(val []rune, pos int) bool {
	before := string(val[:pos])
	const cmd = "/share "
	if len(before) < len(cmd) || !strings.EqualFold(before[:len(cmd)], cmd) {
		return false
	}
	args := before[len(cmd):]
	words, open := scanWords(args, true)
	w := word{start: len(args)}
	if open {
		w = words[len(words)-1]
	}
	cands, dirs := pathCompletions(w.val)
	if len(cands) == 0 {
		return true
	}
	render := func(c string) string {
		final := !dirs[c]
		s := quoteArg(c, w.quote, final)
		if final {
			s += " "
		}
		return s
	}
	var ins []string
	if len(cands) == 1 {
		ins = []string{render(cands[0])}
	} else if lcp := commonPrefix(cands); len(lcp) > len(w.val) {
		ins = []string{quoteArg(lcp, w.quote, false)}
	} else {
		for _, c := range cands {
			ins = append(ins, render(c))
		}
	}
	m.comp = completion{
		active: true,
		path:   true,
		head:   []rune(before[:len(cmd)+w.start]),
		tail:   append([]rune(nil), val[pos:]...),
		cands:  ins,
	}
	m.applyCompletion()
	m.comp.active = len(ins) > 1 // a single result: the next Tab completes afresh
	return true
}
