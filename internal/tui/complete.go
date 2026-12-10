package tui

import "strings"

// completeCmdChan is the Tab completion of command names ("/inv" ->
// "/invite ") and channels ("#ra" -> "#random ", anywhere in the line; in
// the first argument of a channel command also without the '#'). It
// reports whether it handled the word; false lets nick completion run.
// Several candidates cycle on further Tabs like nicks.
func (m *Model) completeCmdChan(val []rune, pos int) bool {
	start := pos
	for start > 0 && val[start-1] != ' ' {
		start--
	}
	word := strings.ToLower(string(val[start:pos]))
	var cands []string
	switch {
	case start == 0 && strings.HasPrefix(word, "/"):
		q, ok := cmdWord(word)
		if !ok {
			return false
		}
		for i := range commands {
			if strings.HasPrefix(commands[i].name, q) {
				cands = append(cands, "/"+commands[i].name)
			}
		}
	case strings.HasPrefix(word, "#"):
		cands = m.chanCands(word)
	case word != "" && m.chanArgAt(val, start):
		cands = m.chanCands("#" + word)
		if len(cands) == 0 {
			return false
		}
	case m.argKindAt(val, start) == argArt:
		cands = m.artCands(word)
	default:
		return false
	}
	if len(cands) == 0 {
		return true // nothing else completes "/x" or "#x"
	}
	sep := " "
	if tail := val[pos:]; len(tail) > 0 && tail[0] == ' ' {
		sep = ""
	}
	for i := range cands {
		cands[i] += sep
	}
	m.comp = completion{
		active: true,
		path:   true, // whole words, inserted as they are
		head:   append([]rune(nil), val[:start]...),
		tail:   append([]rune(nil), val[pos:]...),
		cands:  cands,
	}
	m.applyCompletion()
	m.comp.active = len(cands) > 1 // a single result: the next Tab completes afresh
	return true
}

// chanCands returns the open channels starting with prefix (any case).
func (m *Model) chanCands(prefix string) []string {
	var out []string
	for _, b := range m.buffers {
		if b.isChannel() && strings.HasPrefix(strings.ToLower(b.name), prefix) {
			out = append(out, b.name)
		}
	}
	return out
}

// chanArgAt reports whether the word starting at start is the first
// argument of a command that takes a channel there.
func (m *Model) chanArgAt(val []rune, start int) bool {
	return m.argKindAt(val, start) == argChan
}

// argKindAt is the argKind of the word starting at start when it is the
// first argument of a command; argOther otherwise.
func (m *Model) argKindAt(val []rune, start int) argKind {
	head := string(val[:start])
	if !strings.HasPrefix(head, "/") {
		return argOther
	}
	f := strings.Fields(head)
	if len(f) != 1 || !strings.HasSuffix(head, " ") {
		return argOther
	}
	if c := lookupCmd(strings.ToLower(f[0][1:])); c != nil {
		return c.arg
	}
	return argOther
}
