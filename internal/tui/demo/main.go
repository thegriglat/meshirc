// Command demo runs the meshirc terminal UI against an in-memory fake
// backend (no network): go run ./internal/tui/demo
package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/thegriglat/meshirc/internal/model"
	"github.com/thegriglat/meshirc/internal/tui"
)

func main() {
	nick := flag.String("nick", "me", "own nick")
	every := flag.Duration("every", 3*time.Second, "interval of simulated chatter")
	hist := flag.Int("history", 600, "messages of #demo history (for scrollback)")
	dl := flag.String("downloads", "", "where /get and clicks save files (default: meshirc-demo in the temp dir)")
	flag.Parse()

	fb := tui.NewFakeBackend(*nick)
	fb.DownloadDir = *dl
	fb.SetupDemo(*hist)
	// a file to click on right away (saved to -downloads, then opened)
	fb.AddMessage(model.Message{Buffer: "#demo", Author: tui.FakeBobID, Nick: "bob", Kind: model.KindFile,
		File: &model.FileRef{CID: "bafybeidemonotesdemonotesdemonotesdemonotesdemo", Name: "notes.txt", Size: 1234}})
	// files deep in the history: /files and /files all find them without
	// scrolling back
	long := time.Now().AddDate(0, -2, 0)
	fb.AddMessage(model.Message{Buffer: "#demo", Author: tui.FakeAliceID, Nick: "alice", Kind: model.KindFile,
		Clock: 1, TS: long, File: &model.FileRef{CID: "bafybeidemoslidesdemoslidesdemoslidesdemoslides", Name: "slides.pdf", Size: 3 << 20}})
	fb.AddMessage(model.Message{Buffer: "#random", Author: tui.FakeBobID, Nick: "bob", Kind: model.KindFile,
		TS: long, File: &model.FileRef{CID: "bafybeidemophotodemophotodemophotodemophotodemo", Name: "photo.jpg", Size: 840 << 10}})
	// start like a real node: DHT bootstrapping, channels searching for
	// peers, then alice and bob are found
	fb.SimulateDiscovery(*every)
	fb.AddDemoBlock() // ASCII art, folded: click to expand
	fb.Simulate(*every)
	if err := tui.Run(fb); err != nil {
		fmt.Fprintln(os.Stderr, "demo:", err)
		os.Exit(1)
	}
}
