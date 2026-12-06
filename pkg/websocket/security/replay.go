package security

import (
	"container/list"
	"errors"
	"sync"
	"time"
)

// ErrNonceExpired is returned when a nonce's validity window has passed.
var ErrNonceExpired = errors.New("nonce expired")

// ReplayStore detects replayed message IDs. Record is atomic: it returns true
// if the id was already seen (a replay), false if newly recorded.
type ReplayStore interface {
	// Record registers a nonce id with a TTL. Returns (true, nil) if the id was
	// already seen (duplicate/replay), (false, nil) if newly recorded, or an
	// error on store failure.
	Record(id string) (bool, error)
}

// nonceEntry holds a nonce and its expiry time.
type nonceEntry struct {
	id      string
	expires int64 // unix seconds
}

// MemoryReplayStore is an in-memory ReplayStore with TTL eviction and a bounded
// size to prevent memory exhaustion from nonce flooding.
type MemoryReplayStore struct {
	mu      sync.Mutex
	items   map[string]*list.Element // id -> list element (LRU order)
	lru     *list.List               // front = most recent, back = oldest
	ttl     int64                    // seconds
	maxSize int
}

// NewMemoryReplayStore creates a bounded replay store. Nonces older than ttl
// are evicted; when maxSize is reached the oldest nonce is evicted.
func NewMemoryReplayStore(ttl time.Duration, maxSize int) *MemoryReplayStore {
	if maxSize <= 0 {
		maxSize = 100000
	}
	return &MemoryReplayStore{
		items:   make(map[string]*list.Element, maxSize),
		lru:     list.New(),
		ttl:     int64(ttl.Seconds()),
		maxSize: maxSize,
	}
}

// Record atomically registers a nonce. Returns true if already seen.
func (s *MemoryReplayStore) Record(id string) (bool, error) {
	if id == "" {
		return false, errors.New("nonce id must not be empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.evictLocked(time.Now().Unix())
	if _, exists := s.items[id]; exists {
		// Refresh LRU position: move to front.
		s.lru.MoveToFront(s.items[id])
		return true, nil
	}
	now := time.Now().Unix()
	entry := &nonceEntry{id: id, expires: now + s.ttl}
	elem := s.lru.PushFront(entry)
	s.items[id] = elem
	if s.lru.Len() > s.maxSize {
		s.evictOldestLocked()
	}
	return false, nil
}

// evictLocked removes expired nonces. Caller must hold s.mu.
func (s *MemoryReplayStore) evictLocked(now int64) {
	for s.lru.Len() > 0 {
		e := s.lru.Back()
		if e == nil {
			break
		}
		entry := e.Value.(*nonceEntry)
		if now < entry.expires {
			break
		}
		s.lru.Remove(e)
		delete(s.items, entry.id)
	}
}

// evictOldestLocked removes the oldest nonce to enforce maxSize. Caller must
// hold s.mu.
func (s *MemoryReplayStore) evictOldestLocked() {
	e := s.lru.Back()
	if e != nil {
		entry := e.Value.(*nonceEntry)
		s.lru.Remove(e)
		delete(s.items, entry.id)
	}
}

// Size returns the current number of tracked nonces (for testing/observability).
func (s *MemoryReplayStore) Size() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lru.Len()
}
