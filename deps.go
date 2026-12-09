//go:build tools

// Package meshirc pins dependencies used across packages so that parallel
// work does not fight over go.mod. Remove entries once really imported.
package meshirc

import (
	_ "filippo.io/age"
	_ "github.com/charmbracelet/bubbles/textinput"
	_ "github.com/charmbracelet/bubbles/viewport"
	_ "github.com/charmbracelet/bubbletea"
	_ "github.com/charmbracelet/lipgloss"
	_ "github.com/hsanjuan/ipfs-lite"
	_ "github.com/ipfs/go-ds-leveldb"
	_ "github.com/libp2p/go-libp2p"
	_ "github.com/libp2p/go-libp2p-kad-dht/dual"
	_ "github.com/libp2p/go-libp2p-pubsub"
	_ "github.com/libp2p/go-libp2p/p2p/discovery/mdns"
	_ "github.com/libp2p/go-libp2p/p2p/discovery/routing"
	_ "golang.org/x/crypto/chacha20poly1305"
	_ "golang.org/x/crypto/hkdf"
	_ "modernc.org/sqlite"
)
