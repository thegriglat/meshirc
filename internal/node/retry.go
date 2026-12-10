package node

import (
	"context"
	"errors"
	"sync"

	"github.com/libp2p/go-libp2p/core/peer"
)

// ErrNoDHT is returned by Retry when the node runs without the DHT.
var ErrNoDHT = errors.New("node: no DHT (started with --no-dht)")

// errNoRendezvous: Retry for a topic without a running Rendezvous.
var errNoRendezvous = errors.New("node: no peer search running for this topic")

// retryReq asks a Rendezvous loop to look up its namespaces now. The loop
// answers on found (buffered, so it never blocks on a caller that left).
type retryReq struct{ found chan []peer.ID }

// retrySlot is the kick channel of one running Rendezvous loop. done is
// closed when the loop's context ends, so callers never wait for a loop
// that is gone.
type retrySlot struct {
	c    chan retryReq
	done <-chan struct{}
}

// drain collects r and every other request already waiting, so that
// concurrent Retry calls share one lookup.
func (s *retrySlot) drain(r retryReq) []retryReq {
	reqs := []retryReq{r}
	for {
		select {
		case r := <-s.c:
			reqs = append(reqs, r)
		default:
			return reqs
		}
	}
}

// answerRetries sends the (deduplicated) peers found to every request.
func answerRetries(reqs []retryReq, found []peer.ID) {
	if len(reqs) == 0 {
		return
	}
	seen := make(map[peer.ID]bool, len(found))
	uniq := make([]peer.ID, 0, len(found))
	for _, p := range found {
		if !seen[p] {
			seen[p] = true
			uniq = append(uniq, p)
		}
	}
	for _, r := range reqs {
		r.found <- uniq
	}
}

// retryHub maps topics to the kick channels of their Rendezvous loops.
// The zero value is ready to use.
type retryHub struct {
	mu sync.Mutex
	m  map[string][]*retrySlot
}

func (h *retryHub) add(topic string, done <-chan struct{}) *retrySlot {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.m == nil {
		h.m = map[string][]*retrySlot{}
	}
	s := &retrySlot{c: make(chan retryReq), done: done}
	h.m[topic] = append(h.m[topic], s)
	return s
}

func (h *retryHub) remove(topic string, s *retrySlot) {
	h.mu.Lock()
	defer h.mu.Unlock()
	list := h.m[topic]
	for i, x := range list {
		if x == s {
			list = append(list[:i:i], list[i+1:]...)
			break
		}
	}
	if len(list) == 0 {
		delete(h.m, topic)
	} else {
		h.m[topic] = list
	}
}

// get returns the newest running loop of topic, nil if none.
func (h *retryHub) get(topic string) *retrySlot {
	h.mu.Lock()
	defer h.mu.Unlock()
	list := h.m[topic]
	if len(list) == 0 {
		return nil
	}
	return list[len(list)-1]
}

// slots counts the registered loops (tests).
func (h *retryHub) slots() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, l := range h.m {
		n += len(l)
	}
	return n
}

// Retry makes the running Rendezvous of topic look up its namespaces now
// instead of waiting for its timer, and returns the peers found there
// (without self; they are connected to and allowed on the topic as usual).
// The lookup runs on the Rendezvous goroutine itself, so no goroutine is
// added and concurrent calls for one topic share one lookup. It blocks
// until the lookup is done (at most about 30 s) or ctx ends.
func (n *Node) Retry(ctx context.Context, topic string) ([]peer.ID, error) {
	if n.dht == nil {
		return nil, ErrNoDHT
	}
	s := n.retries.get(topic)
	if s == nil {
		return nil, errNoRendezvous
	}
	req := retryReq{found: make(chan []peer.ID, 1)}
	select {
	case s.c <- req:
	case <-s.done:
		return nil, errNoRendezvous
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case found := <-req.found:
		return found, nil
	case <-s.done:
		return nil, errNoRendezvous
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
