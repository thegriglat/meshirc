package chat

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
)

// User settings (/set). They live in the store under settingPrefix+key and
// survive restarts. downloads and autofetch are applied here; highlight,
// bell and art are only stored for the UI.
const (
	// SettingHighlight: comma-separated words or phrases highlighted like
	// the own nick.
	SettingHighlight = "highlight"
	// SettingBell: "on"/"off": ring the terminal bell on a mention or DM
	// the user is not looking at.
	SettingBell = "bell"
	// SettingDownloads: default directory of Get (unless Options.
	// DownloadDirFixed).
	SettingDownloads = "downloads"
	// SettingAutofetch: auto-fetch limit in MiB, 0 = off.
	SettingAutofetch = "autofetch"
	// SettingArt: how the UI shows blocks (model.KindBlock): "on" in
	// full, "collapsed" (default) long ones folded, "off" as one line.
	SettingArt = "art"
)

const settingPrefix = "set/"

// Limits of setting values.
const (
	maxHighlightWords = 32
	maxHighlightLen   = 64
	maxAutofetchMB    = 1 << 20
)

var settingDescs = map[string]string{
	SettingHighlight: "words to highlight besides your nick, comma-separated",
	SettingBell:      "terminal bell on mentions and DMs you are not looking at (on/off)",
	SettingDownloads: "default directory for /get",
	SettingAutofetch: "fetch files shared in your channels up to this size, MB (0 = off)",
	SettingArt:       "blocks (/art, multi-line pastes): on, collapsed (long ones folded) or off",
}

// SettingKeys lists the setting keys in display order.
func SettingKeys() []string {
	return []string{SettingHighlight, SettingBell, SettingDownloads, SettingAutofetch, SettingArt}
}

// SettingDesc returns the one-line description of a setting key.
func SettingDesc(key string) string { return settingDescs[key] }

// ErrUnknownSetting is returned (wrapped) for keys not in SettingKeys.
var ErrUnknownSetting = errors.New("unknown setting")

func unknownSetting(key string) error {
	return fmt.Errorf("%w %q (known: %s)", ErrUnknownSetting, key, strings.Join(SettingKeys(), ", "))
}

// NormalizeSetting validates value for key and returns its canonical form
// ("" stays "": reset to the default).
func NormalizeSetting(key, value string) (string, error) {
	value = strings.TrimSpace(value)
	if _, ok := settingDescs[key]; !ok {
		return "", unknownSetting(key)
	}
	if value == "" {
		return "", nil
	}
	switch key {
	case SettingHighlight:
		var out []string
		seen := map[string]bool{}
		for _, w := range strings.Split(value, ",") {
			w = strings.Join(strings.Fields(w), " ")
			if w == "" || seen[strings.ToLower(w)] {
				continue
			}
			if len(w) > maxHighlightLen {
				return "", fmt.Errorf("highlight word too long: %q", w)
			}
			for _, r := range w {
				if unicode.IsControl(r) || r == unicode.ReplacementChar {
					return "", fmt.Errorf("invalid character in highlight word %q", w)
				}
			}
			seen[strings.ToLower(w)] = true
			out = append(out, w)
		}
		if len(out) > maxHighlightWords {
			return "", fmt.Errorf("too many highlight words (max %d)", maxHighlightWords)
		}
		return strings.Join(out, ","), nil
	case SettingBell:
		switch strings.ToLower(value) {
		case "on", "yes", "true", "1":
			return "on", nil
		case "off", "no", "false", "0":
			return "off", nil
		}
		return "", fmt.Errorf("bell: want on or off, not %q", value)
	case SettingDownloads:
		p := value
		if p == "~" || strings.HasPrefix(p, "~/") {
			h, err := os.UserHomeDir()
			if err != nil {
				return "", fmt.Errorf("downloads: %w", err)
			}
			p = filepath.Join(h, strings.TrimPrefix(p[1:], "/"))
		}
		p, err := filepath.Abs(p)
		if err != nil {
			return "", fmt.Errorf("downloads: %w", err)
		}
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return "", fmt.Errorf("downloads: %s is not a directory", p)
		}
		return p, nil
	case SettingAutofetch:
		if strings.EqualFold(value, "off") {
			return "0", nil
		}
		n, err := strconv.Atoi(strings.TrimSuffix(strings.ToUpper(value), "MB"))
		if err != nil || n < 0 || n > maxAutofetchMB {
			return "", fmt.Errorf("autofetch: want a size in MB from 0 (off) to %d, not %q", maxAutofetchMB, value)
		}
		return strconv.Itoa(n), nil
	case SettingArt:
		switch v := strings.ToLower(value); v {
		case "on", "collapsed", "off":
			return v, nil
		}
		return "", fmt.Errorf("art: want on, collapsed or off, not %q", value)
	}
	return value, nil
}

// HighlightWords splits a highlight setting value into its words.
func HighlightWords(value string) []string {
	var out []string
	for _, w := range strings.Split(value, ",") {
		if w = strings.TrimSpace(w); w != "" {
			out = append(out, w)
		}
	}
	return out
}

// loadSettings reads the stored settings (called once by New).
func (c *Client) loadSettings() error {
	c.settings = map[string]string{}
	for _, k := range SettingKeys() {
		v, err := c.st.Setting(settingPrefix + k)
		if err != nil {
			return fmt.Errorf("chat: load setting %s: %w", k, err)
		}
		if v, err = NormalizeSetting(k, v); err == nil && v != "" {
			c.settings[k] = v
		}
	}
	return nil
}

// settingDefault is the value of key when it is not set.
func (c *Client) settingDefault(key string) string {
	switch key {
	case SettingBell:
		return "off"
	case SettingArt:
		return "collapsed"
	case SettingDownloads:
		return c.opts.DownloadDir
	case SettingAutofetch:
		if c.opts.AutoFetchMax < 0 {
			return "0"
		}
		return strconv.FormatInt(c.opts.AutoFetchMax>>20, 10)
	}
	return ""
}

// Setting implements Backend.
func (c *Client) Setting(key string) (string, error) {
	if _, ok := settingDescs[key]; !ok {
		return "", unknownSetting(key)
	}
	if key == SettingDownloads && c.opts.DownloadDirFixed {
		return c.opts.DownloadDir, nil
	}
	c.mu.Lock()
	v, ok := c.settings[key]
	c.mu.Unlock()
	if !ok {
		v = c.settingDefault(key)
	}
	return v, nil
}

// SetSetting implements Backend. With Options.DownloadDirFixed a downloads
// value is saved but Setting keeps returning DownloadDir.
func (c *Client) SetSetting(key, value string) (string, error) {
	v, err := NormalizeSetting(key, value)
	if err != nil {
		return "", err
	}
	if c.isClosed() {
		return "", ErrClosed
	}
	if err := c.st.SetSetting(settingPrefix+key, v); err != nil {
		return "", fmt.Errorf("chat: save setting %s: %w", key, err)
	}
	c.mu.Lock()
	if v == "" {
		delete(c.settings, key)
	} else {
		c.settings[key] = v
	}
	c.mu.Unlock()
	if v == "" {
		return c.Setting(key)
	}
	return v, nil
}

// downloadDir is the effective default directory of Get.
func (c *Client) downloadDir() string {
	v, _ := c.Setting(SettingDownloads)
	return v
}

// autoFetchMax is the effective auto-fetch limit in bytes, negative = off.
func (c *Client) autoFetchMax() int64 {
	c.mu.Lock()
	v, ok := c.settings[SettingAutofetch]
	c.mu.Unlock()
	if !ok {
		return c.opts.AutoFetchMax
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return c.opts.AutoFetchMax
	}
	if n == 0 {
		return -1
	}
	return n << 20
}
