package node

import (
	"context"
	"errors"
	"sync"

	pubsub "github.com/libp2p/go-libp2p-pubsub"
	"github.com/libp2p/go-libp2p/core/peer"
)

type topic struct {
	n   *Node
	t   *pubsub.Topic
	sub *pubsub.Subscription
	eh  *pubsub.TopicEventHandler

	msgs  chan TopicMsg
	joins chan peer.ID

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	once     sync.Once
	closeErr error
}

// Join subscribes to a gossipsub topic.
func (n *Node) Join(name string) (Topic, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return nil, errors.New("node: closed")
	}
	pt, err := n.ps.Join(name)
	if err != nil {
		return nil, err
	}
	eh, err := pt.EventHandler()
	if err != nil {
		_ = pt.Close()
		return nil, err
	}
	sub, err := pt.Subscribe()
	if err != nil {
		eh.Cancel()
		_ = pt.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(n.ctx)
	t := &topic{
		n: n, t: pt, sub: sub, eh: eh,
		msgs:   make(chan TopicMsg, 256),
		joins:  make(chan peer.ID, 64),
		ctx:    ctx,
		cancel: cancel,
	}
	t.wg.Add(2)
	go t.readMessages()
	go t.readEvents()
	n.topics[t] = struct{}{}
	return t, nil
}

func (t *topic) readMessages() {
	defer t.wg.Done()
	self := t.n.host.ID()
	for {
		m, err := t.sub.Next(t.ctx)
		if err != nil {
			return
		}
		from := m.GetFrom()
		if from == self {
			continue
		}
		select {
		case t.msgs <- TopicMsg{From: from, Data: m.Data}:
		case <-t.ctx.Done():
			return
		}
	}
}

func (t *topic) readEvents() {
	defer t.wg.Done()
	for {
		ev, err := t.eh.NextPeerEvent(t.ctx)
		if err != nil {
			return
		}
		t.n.changed()
		if ev.Type != pubsub.PeerJoin {
			continue
		}
		select {
		case t.joins <- ev.Peer:
		case <-t.ctx.Done():
			return
		}
	}
}

func (t *topic) Publish(ctx context.Context, data []byte) error {
	return t.t.Publish(ctx, data)
}

func (t *topic) Messages() <-chan TopicMsg { return t.msgs }
func (t *topic) PeerJoins() <-chan peer.ID { return t.joins }
func (t *topic) Peers() []peer.ID          { return t.t.ListPeers() }

func (t *topic) Close() error {
	t.once.Do(func() {
		t.cancel()
		t.sub.Cancel()
		t.eh.Cancel()
		t.wg.Wait()
		close(t.msgs)
		close(t.joins)
		t.closeErr = t.t.Close()
		t.n.mu.Lock()
		delete(t.n.topics, t)
		t.n.mu.Unlock()
	})
	return t.closeErr
}
