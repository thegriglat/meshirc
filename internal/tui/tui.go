// Package tui is the bubbletea terminal UI. It only talks to chat.Backend.
package tui

import (
	tea "github.com/charmbracelet/bubbletea"

	"github.com/thegriglat/meshirc/internal/chat"
)

// Options tune the UI.
type Options struct {
	// ArtDir is the /art folder ("" = art.DefaultDir()).
	ArtDir string
}

// Run starts the UI and blocks until the user quits. Quitting (Ctrl+C or
// /quit) calls b.Close.
func Run(b chat.Backend) error { return RunWith(b, Options{}) }

// RunWith is Run with options.
func RunWith(b chat.Backend, o Options) error {
	m := newModel(b, true)
	m.artDir = o.ArtDir
	p := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion(), tea.WithReportFocus())
	_, err := p.Run()
	return err
}
