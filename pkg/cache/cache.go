package cache

import (
	"sync"
	"time"
)

type Item[T any] struct {
	Value      T
	Expiration int64
}

// Cache is a generic in-memory cache with TTL expiry and background cleanup
type Cache[T any] struct {
	items     map[string]Item[T]
	mu        sync.RWMutex
	stopCh    chan struct{}
	closeOnce sync.Once
}

func New[T any]() *Cache[T] {
	c := &Cache[T]{
		items:  make(map[string]Item[T]),
		stopCh: make(chan struct{}),
	}
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				c.Cleanup()
			case <-c.stopCh:
				return
			}
		}
	}()
	return c
}

// Close stops the background cleanup goroutine
func (c *Cache[T]) Close() {
	c.closeOnce.Do(func() {
		if c.stopCh != nil {
			close(c.stopCh)
		}
	})
}

// Set adds an item to the cache with a TTL (duration)
func (c *Cache[T]) Set(key string, value T, ttl time.Duration) {
	var exp int64
	if ttl > 0 {
		exp = time.Now().Add(ttl).UnixNano()
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.items == nil {
		c.items = make(map[string]Item[T])
	}
	c.items[key] = Item[T]{
		Value:      value,
		Expiration: exp,
	}
}

// Get retrieves an item from the cache
func (c *Cache[T]) Get(key string) (T, bool) {
	var zero T
	c.mu.RLock()
	item, found := c.items[key]
	if !found {
		c.mu.RUnlock()
		return zero, false
	}

	if item.Expiration > 0 && time.Now().UnixNano() > item.Expiration {
		// Upgrade to write lock and re-verify: a concurrent Set may have
		// refreshed the value between our read and the lock acquisition.
		c.mu.RUnlock()
		c.mu.Lock()
		item, found = c.items[key]
		if found && item.Expiration > 0 && time.Now().UnixNano() > item.Expiration {
			delete(c.items, key)
			item = Item[T]{}
			found = false
		}
		c.mu.Unlock()
		if !found {
			return zero, false
		}
		return item.Value, true
	}
	c.mu.RUnlock()

	return item.Value, true
}

// Delete removes an item from the cache
func (c *Cache[T]) Delete(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.items, key)
}

// Cleanup removes expired items
func (c *Cache[T]) Cleanup() {
	now := time.Now().UnixNano()

	c.mu.RLock()
	expired := make([]string, 0)
	for k, v := range c.items {
		if v.Expiration > 0 && now > v.Expiration {
			expired = append(expired, k)
		}
	}
	c.mu.RUnlock()

	for _, k := range expired {
		c.mu.Lock()
		if item, ok := c.items[k]; ok && item.Expiration > 0 && now >= item.Expiration {
			delete(c.items, k)
		}
		c.mu.Unlock()
	}
}
