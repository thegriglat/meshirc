package chat

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/thegriglat/meshirc/internal/node"
)

// ErrNotConnected: Ping found no connection to the peer (connect == false)
// or could not make one (connect == true).
var ErrNotConnected = node.ErrNotConnected

// ErrNoDHT: Retry on a node without the DHT (--no-dht).
var ErrNoDHT = node.ErrNoDHT

// PingResult is the outcome of Ping. Peer is set whenever target resolved,
// also with ErrNotConnected.
type PingResult struct {
	Peer    string        // peer ID
	RTT     time.Duration // round trip time
	Relayed bool          // only relayed connections (RTT includes the relay)
}

// Ping implements Backend.
func (c *Client) Ping(ctx context.Context, target string, connect bool) (PingResult, error) {
	if c.isClosed() {
		return PingResult{}, ErrClosed
	}
	p, err := c.resolvePeer(strings.TrimPrefix(strings.TrimSpace(target), "@"))
	if err != nil {
		return PingResult{}, err
	}
	res := PingResult{Peer: p.String()}
	r, err := c.n.Ping(ctx, p, connect)
	if err != nil {
		if errors.Is(err, node.ErrNotConnected) {
			c.logf("chat: ping %s: %v", p, err)
			return res, ErrNotConnected
		}
		return res, fmt.Errorf("ping %s: %w", c.displayNick(res.Peer), err)
	}
	res.RTT, res.Relayed = r.RTT, r.Relayed
	return res, nil
}

// Retry implements Backend.
func (c *Client) Retry(ctx context.Context, name string) (int, error) {
	if c.isClosed() {
		return 0, ErrClosed
	}
	var chans []*channel
	if name == "" {
		chans = c.sortedChannels()
		if len(chans) == 0 {
			return 0, errors.New("no channels joined")
		}
	} else {
		ch := c.channel(name)
		if ch == nil {
			return 0, fmt.Errorf("not in %s", name)
		}
		chans = []*channel{ch}
	}
	var (
		mu    sync.Mutex
		found = map[peer.ID]bool{}
		errs  []error
		wg    sync.WaitGroup
	)
	for _, ch := range chans {
		wg.Add(1)
		go func(ch *channel) {
			defer wg.Done()
			ps, err := c.n.Retry(ctx, ch.keys.Topic)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if !errors.Is(err, node.ErrNoDHT) {
					err = fmt.Errorf("%s: %w", ch.name, err)
				}
				errs = append(errs, err)
				return
			}
			for _, p := range ps {
				found[p] = true
			}
		}(ch)
	}
	wg.Wait()
	c.kickPeers()
	if len(errs) == len(chans) {
		return 0, errs[0]
	}
	return len(found), nil
}
