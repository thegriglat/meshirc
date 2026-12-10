package node

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/protocol/ping"
)

// ErrNotConnected is returned by Ping with connect == false when there is
// no connection to the peer.
var ErrNotConnected = errors.New("node: not connected")

// PingConnectTimeout bounds the connection attempt of Ping(connect=true).
const PingConnectTimeout = 10 * time.Second

// pingTimeout bounds one ping round trip.
const pingTimeout = 15 * time.Second

// PingResult is the outcome of a successful Ping.
type PingResult struct {
	RTT time.Duration
	// Relayed: every connection to the peer goes through a relay
	// (p2p-circuit), so RTT includes the relay hop.
	Relayed bool
}

// Reach makes sure there is a connection to p, connecting (DHT lookup if
// needed) for up to PingConnectTimeout. Unlike Connect it does not trust p
// for gossipsub. Failure matches ErrNotConnected.
func (n *Node) Reach(ctx context.Context, p peer.ID) error {
	if n.Online(p) {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, PingConnectTimeout)
	defer cancel()
	if err := n.connectID(cctx, p); err != nil {
		return fmt.Errorf("%w: %v", ErrNotConnected, err)
	}
	return nil
}

// Ping measures the round trip time to p with the standard libp2p ping
// protocol (/ipfs/ping/1.0.0, served by every libp2p host). Without a
// connection it returns ErrNotConnected, or with connect == true first
// tries to connect (DHT lookup if needed) for up to PingConnectTimeout.
func (n *Node) Ping(ctx context.Context, p peer.ID, connect bool) (PingResult, error) {
	if p == n.host.ID() {
		return PingResult{}, errors.New("node: cannot ping self")
	}
	if n.host.Network().Connectedness(p) != network.Connected {
		if !connect {
			return PingResult{}, ErrNotConnected
		}
		cctx, cancel := context.WithTimeout(ctx, PingConnectTimeout)
		err := n.connectID(cctx, p)
		cancel()
		if err != nil {
			return PingResult{}, fmt.Errorf("%w: %v", ErrNotConnected, err)
		}
	}
	pctx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()
	res, ok := <-ping.Ping(pctx, n.host, p)
	if !ok {
		return PingResult{}, pctx.Err()
	}
	if res.Error != nil {
		return PingResult{}, fmt.Errorf("node: ping: %w", res.Error)
	}
	return PingResult{RTT: res.RTT, Relayed: n.relayedOnly(p)}, nil
}

// relayedOnly reports whether all connections to p are relayed.
func (n *Node) relayedOnly(p peer.ID) bool {
	conns := n.host.Network().ConnsToPeer(p)
	if len(conns) == 0 {
		return false
	}
	for _, c := range conns {
		if !c.Stat().Limited && !isCircuit(c.RemoteMultiaddr().String()) {
			return false
		}
	}
	return true
}

func isCircuit(addr string) bool { return strings.Contains(addr, "/p2p-circuit") }
