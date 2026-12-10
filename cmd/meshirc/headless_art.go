package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/thegriglat/meshirc/internal/art"
	"github.com/thegriglat/meshirc/internal/model"
	"github.com/thegriglat/meshirc/internal/tui"
)

// Blocks and /art in headless mode. A received block (model.KindBlock) is
// a header line followed by its lines, each prefixed with "| " (so a
// reader can tell them from event lines without counting):
//
//	BLOCK <buffer> <nick·abcd> <n>      then exactly n lines:
//	| <line>                            block line, control characters escaped
//
// /art without arguments lists the arts, then their folder:
//
//	ART <name> builtin|own|override [path]
//	OK <n> arts, folder <dir>
//
// "/art --init" answers "OK copied <n> arts to <dir>"; "/art name args…"
// sends the block to the current buffer (a non-ASCII warning comes as
// NOTICE).

// formatBlock renders a block message for formatEvent.
func formatBlock(buf string, m *model.Message) string {
	var lines []string
	if t := model.ClipBlock(m.Text); t != "" {
		lines = strings.Split(t, "\n")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "BLOCK %s %s %d", buf, who(m), len(lines))
	for _, l := range lines {
		b.WriteString("\n| ")
		b.WriteString(escape(l))
	}
	return b.String()
}

func (h *headless) artFolder() (string, error) {
	if h.artDir != "" {
		return h.artDir, nil
	}
	return art.DefaultDir()
}

func (h *headless) artCmd(ctx context.Context, cmd tui.Command) error {
	dir, dirErr := h.artFolder()
	name, rest, _ := strings.Cut(cmd.Text, " ")
	switch name {
	case "":
		es, err := art.List(dir)
		for _, e := range es {
			switch {
			case e.Builtin():
				h.printf("ART %s builtin", e.Name)
			case e.Overrides:
				h.printf("ART %s override %s", e.Name, escape(e.Path))
			default:
				h.printf("ART %s own %s", e.Name, escape(e.Path))
			}
		}
		if err != nil {
			h.printf("ERROR * art folder: %s", escape(err.Error()))
		}
		if dirErr != nil {
			dir = "-"
		}
		h.printf("OK %d arts, folder %s", len(es), escape(dir))
		return nil
	case "--init":
		if dirErr != nil {
			return dirErr
		}
		wrote, err := art.Init(dir)
		if err != nil {
			return err
		}
		h.printf("OK copied %d arts to %s", len(wrote), escape(dir))
		return nil
	}
	if h.cur == "" {
		return fmt.Errorf("no current buffer (use /join or /buffer)")
	}
	block, warn, err := tui.ArtBlock(dir, strings.ToLower(name), h.c.Nick(), strings.Fields(rest))
	if err != nil {
		return err
	}
	if warn != "" {
		h.printf("NOTICE %s %s", bufName(h.cur), escape(warn))
	}
	return h.c.Send(ctx, h.cur, model.KindBlock, block)
}
