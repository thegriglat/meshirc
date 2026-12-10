package tui

// /set and the settings the UI applies itself: highlight words, the
// terminal bell and the art mode (block.go).

import (
	"context"
	"io"
	"os"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/thegriglat/meshirc/internal/chat"
)

// bellOut receives the terminal bell (BEL). Tests replace it.
var bellOut io.Writer = os.Stdout

// loadSettings reads the UI settings from the backend (memory only).
func (m *Model) loadSettings() {
	for _, k := range []string{chat.SettingHighlight, chat.SettingBell, chat.SettingArt} {
		if v, err := m.b.Setting(k); err == nil {
			m.applySetting(k, v)
		}
	}
}

// applySetting applies a setting value the UI uses.
func (m *Model) applySetting(key, value string) {
	switch key {
	case chat.SettingHighlight:
		m.misc.highlight = chat.HighlightWords(value)
	case chat.SettingBell:
		m.misc.bell = value == "on"
	case chat.SettingArt:
		_ = m.setArtMode(value) // validated by the backend
	}
}

func showValue(v string) string {
	if v == "" {
		return "(none)"
	}
	return v
}

// setCmd runs /set: list, show one or change one.
func (m *Model) setCmd(here string, c Command) tea.Cmd {
	b := m.b
	if c.Target == "" {
		m.addLine(here, itemNotice, "settings (/set key value, /set key - resets):")
		for _, k := range chat.SettingKeys() {
			v, _ := b.Setting(k)
			m.addLine(here, itemNotice, "  "+padRight(k, 10)+" = "+showValue(v)+"  — "+chat.SettingDesc(k))
		}
		return nil
	}
	v, err := b.Setting(c.Target)
	if err != nil {
		m.addLine(here, itemError, err.Error())
		return nil
	}
	if c.N == 0 {
		m.addLine(here, itemNotice, c.Target+" = "+showValue(v)+"  — "+chat.SettingDesc(c.Target))
		return nil
	}
	key, val := c.Target, c.Text
	return m.do(here, func(context.Context) (tea.Msg, error) {
		saved, err := b.SetSetting(key, val)
		if err != nil {
			return nil, err
		}
		eff, _ := b.Setting(key)
		return settingMsg{buffer: here, key: key, value: saved, effective: eff}, nil
	})
}

func padRight(s string, w int) string {
	for len(s) < w {
		s += " "
	}
	return s
}

// isHighlight reports whether text mentions one of the /set highlight
// words (whole words, case-insensitive), the way the own nick is matched.
func (m *Model) isHighlight(text string) bool {
	for _, w := range m.misc.highlight {
		if mentions(text, w) {
			return true
		}
	}
	return false
}

// markHighlight highlights a received message that mentions a highlight
// word.
func (m *Model) markHighlight(it *item) {
	if it.highlight || it.kind != itemMsg || it.msg == nil || it.msg.Mine {
		return
	}
	if m.isHighlight(it.msg.Text) {
		it.highlight = true
		it.cache = nil
	}
}

// noteMessage runs for every new live message in b: highlight words, and
// the bell for a mention or DM the user is not looking at.
func (m *Model) noteMessage(b *buffer, it *item) {
	m.markHighlight(it)
	if !m.misc.bell || it.msg == nil || it.msg.Mine {
		return
	}
	if (it.highlight || b.isDM()) && (m.misc.blurred || b != m.current()) {
		_, _ = io.WriteString(bellOut, "\a")
	}
}
