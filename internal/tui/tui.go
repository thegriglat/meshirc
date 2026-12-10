// Package tui is the bubbletea terminal UI. It only talks to chat.Backend.
package tui

import (
	tea "github.com/charmbracelet/bubbletea"

	"github.com/thegriglat/meshirc/internal/chat"
)

// Run starts the UI and blocks until the user quits. Quitting (Ctrl+C or
// /quit) calls b.Close.
func Run(b chat.Backend) error {
	m := newModel(b, true)
	p := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion(), tea.WithReportFocus())
	_, err := p.Run()
	return err
}
