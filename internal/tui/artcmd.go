package tui

import (
	"errors"
	"fmt"
	"os"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/thegriglat/meshirc/internal/art"
	"github.com/thegriglat/meshirc/internal/model"
)

// /art sends a text file as a block (see package art):
//
//	/art                 list the arts and the art folder
//	/art name [args…]    send art name to the current buffer
//	/art --init          copy the built-in arts into the art folder

const artInit = "--init"

// artFolder is the user's art folder: Options.ArtDir, else art.DefaultDir.
func (m *Model) artFolder() (string, error) {
	if m.artDir != "" {
		return m.artDir, nil
	}
	return art.DefaultDir()
}

func (m *Model) executeArt(c Command) tea.Cmd {
	cur := m.current()
	here := cur.name
	fail := func(err error) tea.Cmd {
		m.addLine(here, itemError, err.Error())
		return nil
	}
	dir, dirErr := m.artFolder()
	name, rest := nextToken(c.Text)
	switch name {
	case "":
		for _, l := range artListing(dir, dirErr) {
			m.addLine(here, itemNotice, l)
		}
		return nil
	case artInit:
		if dirErr != nil {
			return fail(fmt.Errorf("no art folder: %w", dirErr))
		}
		wrote, err := art.Init(dir)
		if err != nil {
			return fail(err)
		}
		msg := "the built-in arts are all there already"
		if len(wrote) > 0 {
			msg = fmt.Sprintf("copied %d: %s", len(wrote), strings.Join(wrote, " "))
		}
		m.addLine(here, itemNotice, "art folder "+tildePath(dir)+": "+msg)
		return nil
	}
	if !cur.isChannel() && !cur.isDM() {
		return fail(errNoChannel)
	}
	block, warn, err := ArtBlock(dir, strings.ToLower(name), m.nick, strings.Fields(rest))
	if err != nil {
		return fail(err)
	}
	if warn != "" {
		m.addLine(here, itemNotice, warn)
	}
	return m.sendBlock(here, block)
}

// ArtBlock loads art name from dir (or the built-in set), fills in its
// placeholders and checks it as a block: the text to send with
// model.KindBlock. warn is a line for the sender ("" = none). The TUI and
// headless mode share it.
func ArtBlock(dir, name, me string, args []string) (block, warn string, err error) {
	text, err := art.Load(dir, name)
	if err != nil {
		return "", "", err
	}
	out, err := art.Expand(text, me, args)
	if ae := (*art.ArgsError)(nil); errors.As(err, &ae) {
		return "", "", fmt.Errorf("art %s %v: %s", name, err, art.Usage(name, text))
	}
	if err != nil {
		return "", "", err
	}
	block, err = model.CheckBlock(out)
	if err != nil {
		return "", "", fmt.Errorf("art %s: %w", name, err)
	}
	if art.NonASCII(block) {
		warn = "art " + name + " has non-ASCII characters: some terminals (the Windows console) may show boxes"
	}
	return block, warn, nil
}

// artListing is what /art without arguments shows.
func artListing(dir string, dirErr error) []string {
	es, err := art.List(dir)
	var all, builtin, own, over []string
	for _, e := range es {
		all = append(all, e.Name)
		switch {
		case e.Builtin():
			builtin = append(builtin, e.Name)
		default:
			own = append(own, e.Name)
			if e.Overrides {
				over = append(over, e.Name)
			}
		}
	}
	out := []string{"arts: " + strings.Join(all, " ") + " — /art name [args…] sends one as a block"}
	if len(own) > 0 {
		l := fmt.Sprintf("built-in: %s; yours: %s", orNone(builtin), strings.Join(own, " "))
		if len(over) > 0 {
			l += " (in place of the built-in " + strings.Join(over, " ") + ")"
		}
		out = append(out, l)
	}
	switch {
	case dirErr != nil:
		out = append(out, "no art folder: "+dirErr.Error())
	case err != nil:
		out = append(out, "art folder "+tildePath(dir)+": "+err.Error())
	default:
		if _, serr := os.Stat(dir); serr != nil {
			out = append(out, "art folder "+tildePath(dir)+" does not exist: create it and put name.txt files there, "+
				"or /art --init to start from the built-in ones")
		} else {
			out = append(out, "art folder: "+tildePath(dir)+" (name.txt; {me} = your nick, {1} {2}… = arguments, {{ }} = braces)")
		}
	}
	return out
}

func orNone(ss []string) string {
	if len(ss) == 0 {
		return "none"
	}
	return strings.Join(ss, " ")
}

// artCands completes the first argument of /art: art names and --init.
func (m *Model) artCands(prefix string) []string {
	dir, _ := m.artFolder()
	es, _ := art.List(dir)
	var out []string
	for _, e := range es {
		if strings.HasPrefix(e.Name, prefix) {
			out = append(out, e.Name)
		}
	}
	if strings.HasPrefix(artInit, prefix) && prefix != "" {
		out = append(out, artInit)
	}
	return out
}
