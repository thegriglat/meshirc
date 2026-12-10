package chat

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ipfs/go-cid"

	"github.com/thegriglat/meshirc/internal/model"
)

// validReply checks the ID a received reply points to: a log entry CID.
func validReply(id string) bool {
	if len(id) > 128 {
		return false
	}
	_, err := cid.Decode(id)
	return err == nil
}

// Reply implements Backend.
func (c *Client) Reply(ctx context.Context, buffer, msgID, text string) error {
	if !strings.HasPrefix(buffer, "#") {
		return errors.New("replies work in channels only")
	}
	if err := validText(text); err != nil {
		return err
	}
	if c.isClosed() {
		return ErrClosed
	}
	ch := c.channel(buffer)
	if ch == nil {
		return fmt.Errorf("not in %s", buffer)
	}
	if _, ok, err := c.st.Quote(buffer, msgID); err != nil {
		return err
	} else if !ok || !validReply(msgID) {
		return errors.New("no such message to reply to")
	}
	body := c.body(model.KindText, text)
	body.Reply = msgID
	return ch.send(ctx, body)
}
