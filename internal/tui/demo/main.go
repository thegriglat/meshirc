// Command demo runs the meshirc terminal UI against an in-memory fake
// backend (no network): go run ./internal/tui/demo
package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/thegriglat/meshirc/internal/tui"
)

func main() {
	nick := flag.String("nick", "me", "own nick")
	every := flag.Duration("every", 3*time.Second, "interval of simulated chatter")
	hist := flag.Int("history", 600, "messages of #demo history (for scrollback)")
	flag.Parse()

	fb := tui.NewFakeBackend(*nick)
	fb.SetupDemo(*hist)
	fb.Simulate(*every)
	if err := tui.Run(fb); err != nil {
		fmt.Fprintln(os.Stderr, "demo:", err)
		os.Exit(1)
	}
}
