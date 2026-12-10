package mlog

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/ipfs/go-cid"
	"github.com/libp2p/go-libp2p/core/peer"
)

// ErrNotFound is returned by MemBlockStore.Get for a missing block.
var ErrNotFound = errors.New("mlog: block not found")

// MemBlockStore is an in-memory BlockStore for tests. If Remote is set, Get
// falls back to it for blocks missing locally (simulating a network fetch);
// fetched blocks are verified against the CID and stored locally.
type MemBlockStore struct {
	mu     sync.Mutex
	blocks map[cid.Cid][]byte

	// Remote, if non-nil, is consulted by Get for missing blocks.
	Remote func(ctx context.Context, c cid.Cid) ([]byte, error)
}

var _ BlockStore = (*MemBlockStore)(nil)

// NewMemBlockStore returns an empty MemBlockStore.
func NewMemBlockStore() *MemBlockStore {
	return &MemBlockStore{blocks: map[cid.Cid][]byte{}}
}

// Put stores data and returns its CIDv1 (raw, sha2-256).
func (s *MemBlockStore) Put(ctx context.Context, data []byte) (cid.Cid, error) {
	c := blockCID(data)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.blocks[c]; !ok {
		s.blocks[c] = append([]byte(nil), data...)
	}
	return c, nil
}

// Get returns the block c, falling back to Remote if set.
func (s *MemBlockStore) Get(ctx context.Context, c cid.Cid) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	b, ok := s.blocks[c]
	remote := s.Remote
	s.mu.Unlock()
	if ok {
		return append([]byte(nil), b...), nil
	}
	if remote == nil {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, c)
	}
	b, err := remote(ctx, c)
	if err != nil {
		return nil, err
	}
	if got := blockCID(b); !got.Equals(c) {
		return nil, fmt.Errorf("mlog: remote returned block %s for %s", got, c)
	}
	if _, err := s.Put(ctx, b); err != nil {
		return nil, err
	}
	return append([]byte(nil), b...), nil
}

// Has reports whether c is stored locally (Remote is not consulted).
func (s *MemBlockStore) Has(ctx context.Context, c cid.Cid) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.blocks[c]
	return ok, nil
}

// Len returns the number of locally stored blocks.
func (s *MemBlockStore) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.blocks)
}

// MemState is an in-memory State for tests.
type MemState struct {
	mu    sync.Mutex
	known map[string]map[cid.Cid]uint64
	heads map[string][]cid.Cid
	drops map[dropKey]bool
}

var _ State = (*MemState)(nil)

// NewMemState returns an empty MemState.
func NewMemState() *MemState {
	return &MemState{known: map[string]map[cid.Cid]uint64{}, heads: map[string][]cid.Cid{}}
}

// IsKnown implements State.
func (s *MemState) IsKnown(logID string, c cid.Cid) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.known[logID][c]
	return ok, nil
}

// MarkKnown implements State.
func (s *MemState) MarkKnown(logID string, c cid.Cid, clock uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.known[logID]
	if m == nil {
		m = map[cid.Cid]uint64{}
		s.known[logID] = m
	}
	m[c] = clock
	return nil
}

// Heads implements State.
func (s *MemState) Heads(logID string) ([]cid.Cid, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]cid.Cid(nil), s.heads[logID]...), nil
}

// SetHeads implements State.
func (s *MemState) SetHeads(logID string, heads []cid.Cid) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.heads[logID] = append([]cid.Cid(nil), heads...)
	return nil
}

// KnownCount returns how many entries of logID are marked known.
func (s *MemState) KnownCount(logID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.known[logID])
}

// Delete implements BlockStore.
func (s *MemBlockStore) Delete(ctx context.Context, c cid.Cid) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.blocks, c)
	return nil
}

type dropKey struct {
	log    string
	target cid.Cid
	author peer.ID
}

// AddDrop implements State.
func (s *MemState) AddDrop(logID string, target cid.Cid, author peer.ID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.drops == nil {
		s.drops = map[dropKey]bool{}
	}
	s.drops[dropKey{logID, target, author}] = true
	return nil
}

// IsDropped implements State.
func (s *MemState) IsDropped(logID string, target cid.Cid, author peer.ID) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.drops[dropKey{logID, target, author}], nil
}
