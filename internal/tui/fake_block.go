package tui

import "github.com/thegriglat/meshirc/internal/model"

// demoArt is bob's block in the demo: long enough to fold.
const demoArt = `      .--.          .--.
     ( a  )--------( b  )
      '--'  \      '--'
        |    \       |
      .--.    \    .--.
     ( c  )----\--( d  )
      '--'      \  '--'
               ( me )
   every peer is a relay:
   no servers, no accounts`

// AddDemoBlock stores a block (ASCII art) from bob at the end of #demo's
// history, without an event.
func (f *FakeBackend) AddDemoBlock() model.Message {
	return f.AddMessage(model.Message{Buffer: "#demo", Author: FakeBobID, Nick: "bob",
		Kind: model.KindBlock, Text: demoArt})
}
