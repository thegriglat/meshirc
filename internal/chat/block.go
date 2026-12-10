package chat

import "github.com/thegriglat/meshirc/internal/model"

// Blocks (model.KindBlock) travel like text messages: Body.Text holds the
// lines joined with "\n". The sender normalizes the text and refuses a
// block beyond the limits (model.CheckBlock); a receiver cuts what it gets
// to the same limits (model.ClipBlock), so a modified client cannot flood
// the timeline with a thousand-line block.

// prepareBlock is the sending side: the text to put into the body.
func prepareBlock(text string) (string, error) { return model.CheckBlock(text) }

// receivedBlock is the receiving side: the text to show, "" to drop the
// message.
func receivedBlock(text string) string { return model.ClipBlock(text) }
