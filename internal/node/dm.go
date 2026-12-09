package node

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
)

const dmTimeout = 30 * time.Second

// Wire format: one message per stream, uvarint(len) || payload. The receiver
// closes the stream after reading, which the sender waits for as an ack.

// SendDirect opens a DMProtocol stream to p (connecting first if needed) and
// writes one length-prefixed message (max 64 KiB).
func (n *Node) SendDirect(ctx context.Context, p peer.ID, data []byte) error {
	if len(data) > MaxDirectSize {
		return fmt.Errorf("node: direct message too large (%d > %d)", len(data), MaxDirectSize)
	}
	if p == n.host.ID() {
		return errors.New("node: cannot send direct message to self")
	}
	if n.host.Network().Connectedness(p) != network.Connected {
		if err := n.Connect(ctx, p.String()); err != nil {
			return err
		}
	}
	s, err := n.host.NewStream(ctx, p, DMProtocol)
	if err != nil {
		return fmt.Errorf("node: open dm stream: %w", err)
	}
	defer s.Close()
	deadline := time.Now().Add(dmTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = s.SetDeadline(deadline)

	buf := make([]byte, binary.MaxVarintLen64+len(data))
	k := binary.PutUvarint(buf, uint64(len(data)))
	k += copy(buf[k:], data)
	if _, err := s.Write(buf[:k]); err != nil {
		_ = s.Reset()
		return fmt.Errorf("node: write dm: %w", err)
	}
	if err := s.CloseWrite(); err != nil {
		_ = s.Reset()
		return fmt.Errorf("node: write dm: %w", err)
	}
	// Wait for the receiver to close its side (delivery ack).
	if _, err := io.Copy(io.Discard, io.LimitReader(s, 1)); err != nil {
		_ = s.Reset()
		return fmt.Errorf("node: dm ack: %w", err)
	}
	return nil
}

// Direct returns incoming direct messages. The channel is closed on Close.
func (n *Node) Direct() <-chan DirectMsg { return n.direct }

func (n *Node) handleDM(s network.Stream) {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		_ = s.Reset()
		return
	}
	n.dmWG.Add(1)
	n.mu.Unlock()
	defer n.dmWG.Done()

	_ = s.SetReadDeadline(time.Now().Add(dmTimeout))
	r := bufio.NewReader(io.LimitReader(s, binary.MaxVarintLen64+MaxDirectSize))
	size, err := binary.ReadUvarint(r)
	if err != nil || size > MaxDirectSize {
		_ = s.Reset()
		return
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(r, data); err != nil {
		_ = s.Reset()
		return
	}
	msg := DirectMsg{From: s.Conn().RemotePeer(), Data: data}
	select {
	case n.direct <- msg:
		_ = s.Close()
	case <-n.ctx.Done():
		_ = s.Reset()
	}
}
