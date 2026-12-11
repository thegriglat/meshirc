package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/thegriglat/meshirc/internal/chat"
)

// fakeMisc is the FakeBackend state of away, ping, retry and settings.
type fakeMisc struct {
	mu       sync.Mutex
	away     string
	peerAway map[string]string
	settings map[string]string
}

func (f *FakeBackend) misc() *fakeMisc {
	x := &f.fmisc
	x.mu.Lock()
	if x.settings == nil {
		x.peerAway, x.settings = map[string]string{}, map[string]string{}
	}
	x.mu.Unlock()
	return x
}

// SetAway implements chat.Backend.
func (f *FakeBackend) SetAway(ctx context.Context, text string) error {
	if len(text) > chat.MaxAwayLen {
		return fmt.Errorf("away message too long")
	}
	x := f.misc()
	x.mu.Lock()
	x.away = strings.Join(strings.Fields(text), " ")
	x.mu.Unlock()
	f.mu.Lock()
	f.record("SetAway %s", text)
	f.mu.Unlock()
	f.emit(chat.Event{Type: chat.EvAway, Text: FakeSelfID})
	return nil
}

// Away implements chat.Backend.
func (f *FakeBackend) Away() string {
	x := f.misc()
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.away
}

// PeerAway implements chat.Backend.
func (f *FakeBackend) PeerAway(peerID string) (string, bool) {
	if peerID == FakeSelfID {
		a := f.Away()
		return a, a != ""
	}
	x := f.misc()
	x.mu.Lock()
	defer x.mu.Unlock()
	t, ok := x.peerAway[peerID]
	return t, ok
}

// SetPeerAway sets a fake peer's away state ("" = back) and emits EvAway
// in buffer.
func (f *FakeBackend) SetPeerAway(buffer, peerID, text string) {
	x := f.misc()
	x.mu.Lock()
	if text == "" {
		delete(x.peerAway, peerID)
	} else {
		x.peerAway[peerID] = text
	}
	x.mu.Unlock()
	f.emit(chat.Event{Type: chat.EvAway, Buffer: buffer, Text: peerID})
}

// Ping implements chat.Backend: alice answers in 42 ms, bob is offline.
func (f *FakeBackend) Ping(ctx context.Context, target string, connect bool) (chat.PingResult, error) {
	f.mu.Lock()
	f.record("Ping %s %v", target, connect)
	id, err := f.resolve(strings.TrimPrefix(target, "@"))
	f.mu.Unlock()
	if err != nil {
		return chat.PingResult{}, err
	}
	res := chat.PingResult{Peer: id}
	if id != FakeAliceID {
		return res, chat.ErrNotConnected
	}
	res.RTT = 42 * time.Millisecond
	return res, nil
}

// Retry implements chat.Backend: 2 peers per joined channel.
func (f *FakeBackend) Retry(ctx context.Context, channel string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("Retry %s", channel)
	if channel == "" {
		return 2 * len(f.channels), nil
	}
	if _, ok := f.channels[channel]; !ok {
		return 0, fmt.Errorf("not in %s", channel)
	}
	return 2, nil
}

// Setting implements chat.Backend.
func (f *FakeBackend) Setting(key string) (string, error) {
	if _, err := chat.NormalizeSetting(key, ""); err != nil {
		return "", err
	}
	x := f.misc()
	x.mu.Lock()
	v, ok := x.settings[key]
	x.mu.Unlock()
	if ok {
		return v, nil
	}
	switch key {
	case chat.SettingBell:
		return "off", nil
	case chat.SettingArt:
		return "collapsed", nil
	case chat.SettingAutofetch:
		return "50", nil
	case chat.SettingDownloads:
		if f.DownloadDir != "" {
			return f.DownloadDir, nil
		}
		return filepath.Join(os.TempDir(), "meshirc-demo"), nil
	}
	return "", nil
}

// SetSetting implements chat.Backend.
func (f *FakeBackend) SetSetting(key, value string) (string, error) {
	v, err := chat.NormalizeSetting(key, value)
	if err != nil {
		return "", err
	}
	x := f.misc()
	x.mu.Lock()
	if v == "" {
		delete(x.settings, key)
	} else {
		x.settings[key] = v
	}
	x.mu.Unlock()
	f.mu.Lock()
	f.record("SetSetting %s %s", key, v)
	f.mu.Unlock()
	if v == "" {
		return f.Setting(key)
	}
	return v, nil
}
