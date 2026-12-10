// Command meshirc is a self-contained peer-to-peer IRC-like chat:
// node, storage and terminal UI in one binary.
//
// Files in the data directory: identity.key (libp2p), age.key (age
// identity for addressed invites), ipfs/ (block datastore), meshirc.db
// (SQLite cache) and, in TUI mode, meshirc.log.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/thegriglat/meshirc/internal/chat"
	"github.com/thegriglat/meshirc/internal/keys"
	"github.com/thegriglat/meshirc/internal/node"
	"github.com/thegriglat/meshirc/internal/store"
	"github.com/thegriglat/meshirc/internal/tui"
)

// version is set at build time with -ldflags "-X main.version=…".
var version = "dev"

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

type config struct {
	dataDir   string
	nick      string
	port      int
	noMDNS    bool
	noDHT     bool
	connect   multiFlag
	downloads string
	headless  bool
	artDir    string

	downloadsSet bool // --downloads was given: it beats /set downloads
}

func main() {
	var cfg config
	var showVersion bool
	flag.StringVar(&cfg.dataDir, "data", defaultDataDir(), "data directory")
	flag.StringVar(&cfg.nick, "nick", "", "nick (persisted; default: the saved one, else $USER)")
	flag.IntVar(&cfg.port, "port", 0, "TCP/QUIC listen port (0 = random)")
	flag.BoolVar(&cfg.noMDNS, "no-mdns", false, "disable mDNS LAN discovery")
	flag.BoolVar(&cfg.noDHT, "no-dht", false, "disable the public DHT (no internet discovery)")
	flag.Var(&cfg.connect, "connect", "multiaddr or peer ID to connect to at startup (repeatable)")
	flag.StringVar(&cfg.downloads, "downloads", defaultDownloads(), "default directory for /get (overrides /set downloads)")
	flag.BoolVar(&cfg.headless, "headless", false, "no TUI: commands on stdin, events on stdout")
	flag.StringVar(&cfg.artDir, "art-dir", "", "folder of your /art files (default: <config dir>/meshirc/art)")
	flag.BoolVar(&showVersion, "version", false, "print version and exit")
	flag.Parse()
	flag.Visit(func(f *flag.Flag) { cfg.downloadsSet = cfg.downloadsSet || f.Name == "downloads" })
	if showVersion {
		fmt.Println("meshirc", version)
		return
	}
	if flag.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "meshirc: unexpected arguments: %v\n", flag.Args())
		os.Exit(2)
	}
	if err := run(cfg); err != nil {
		fmt.Fprintln(os.Stderr, "meshirc:", err)
		os.Exit(1)
	}
}

func defaultDataDir() string {
	if d := os.Getenv("XDG_DATA_HOME"); d != "" {
		return filepath.Join(d, "meshirc")
	}
	if h, err := os.UserHomeDir(); err == nil {
		return filepath.Join(h, ".local", "share", "meshirc")
	}
	return "meshirc-data"
}

func defaultDownloads() string {
	if h, err := os.UserHomeDir(); err == nil {
		return filepath.Join(h, "Downloads", "meshirc")
	}
	return "downloads"
}

func run(cfg config) error {
	if err := os.MkdirAll(cfg.dataDir, 0o700); err != nil {
		return err
	}
	// Logs go to stderr in headless mode, to a file under the TUI.
	var logOut io.Writer = os.Stderr
	if !cfg.headless {
		f, err := os.OpenFile(filepath.Join(cfg.dataDir, "meshirc.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
		defer f.Close()
		logOut = f
	}
	logger := log.New(logOut, "", log.LstdFlags)
	log.SetOutput(logOut)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(filepath.Join(cfg.dataDir, "meshirc.db"))
	if err != nil {
		return err
	}
	defer st.Close()
	k, err := keys.LoadOrCreate(filepath.Join(cfg.dataDir, "age.key"))
	if err != nil {
		return err
	}
	nick, err := pickNick(cfg.nick, st)
	if err != nil {
		return err
	}

	startCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	n, err := node.New(startCtx, node.Config{
		DataDir:    cfg.dataDir,
		ListenPort: cfg.port,
		NoMDNS:     cfg.noMDNS,
		NoDHT:      cfg.noDHT,
		Logf:       logger.Printf,
	})
	if err != nil {
		return err
	}
	defer n.Close()

	client, err := chat.New(startCtx, chat.Options{
		Node: n, Store: st, Keys: k, Nick: nick,
		DownloadDir:      cfg.downloads,
		DownloadDirFixed: cfg.downloadsSet,
		Logf:             chat.StdLogf(logger),
	})
	if err != nil {
		return err
	}
	defer client.Close()

	for _, target := range cfg.connect {
		go func(target string) {
			cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			if err := n.Connect(cctx, target); err != nil {
				logger.Printf("connect %s: %v", target, err)
			} else {
				logger.Printf("connected to %s", target)
			}
		}(target)
	}

	if cfg.headless {
		return runHeadless(ctx, client, n, cfg.artDir, os.Stdin, os.Stdout)
	}
	go func() {
		<-ctx.Done()
		client.Close() // makes the TUI quit
	}()
	return tui.RunWith(client, tui.Options{ArtDir: cfg.artDir})
}

// pickNick returns the nick to pass to chat.New: the flag, else "" when one
// is already saved (chat.New loads it), else one derived from $USER.
func pickNick(flagNick string, st *store.Store) (string, error) {
	if flagNick != "" {
		if err := chat.ValidNick(flagNick); err != nil {
			return "", fmt.Errorf("--nick: %w", err)
		}
		return flagNick, nil
	}
	saved, err := st.Setting(chat.SettingNick)
	if err != nil {
		return "", err
	}
	if saved != "" {
		return "", nil
	}
	for _, env := range []string{"USER", "USERNAME", "LOGNAME"} {
		if u := os.Getenv(env); u != "" {
			u = strings.Map(func(r rune) rune {
				if r == ' ' || r == '·' || r < 0x20 {
					return '_'
				}
				return r
			}, u)
			if chat.ValidNick(u) == nil {
				return u, nil
			}
		}
	}
	return "anon", nil
}

var errQuit = errors.New("quit")
