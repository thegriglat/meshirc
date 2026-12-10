package node

import (
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
)

// ConnState is how we are connected to a peer right now.
type ConnState int

const (
	ConnNone    ConnState = iota // no connection
	ConnDirect                   // at least one direct (not relayed) connection
	ConnRelay                    // only through a relay, unlimited
	ConnLimited                  // only through a limited relay (no gossipsub, no DMs)
)

func (s ConnState) String() string {
	switch s {
	case ConnDirect:
		return "direct"
	case ConnRelay:
		return "relay"
	case ConnLimited:
		return "relay (limited)"
	}
	return "not connected"
}

// PeerConnState reports how p is connected (memory only, never blocks).
func (n *Node) PeerConnState(p peer.ID) ConnState {
	conns := n.host.Network().ConnsToPeer(p)
	if len(conns) == 0 {
		return ConnNone
	}
	limited := true
	for _, c := range conns {
		if _, err := c.RemoteMultiaddr().ValueForProtocol(ma.P_CIRCUIT); err != nil {
			return ConnDirect
		}
		if !c.Stat().Limited {
			limited = false
		}
	}
	if limited {
		return ConnLimited
	}
	return ConnRelay
}
