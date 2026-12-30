// Package lru provides a small concurrency-safe least-recently-used cache.
package lru

import (
	"container/list"
	"sync"
)

// Cache keeps at most limit entries and evicts the least recently used one.
// A non-positive limit disables retention.
type Cache[K comparable, V any] struct {
	mu      sync.Mutex
	limit   int
	order   list.List
	entries map[K]*list.Element
}

type entry[K comparable, V any] struct {
	key   K
	value V
}

// New returns a cache with the given capacity.
func New[K comparable, V any](limit int) *Cache[K, V] {
	return &Cache[K, V]{limit: limit, entries: make(map[K]*list.Element, max(limit, 0))}
}

// Get returns the cached value and promotes it to most recently used.
func (cache *Cache[K, V]) Get(key K) (V, bool) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	element, exists := cache.entries[key]
	if !exists {
		var zero V
		return zero, false
	}
	cache.order.MoveToFront(element)
	//nolint:forcetypeassert // List entries are created only as *entry[K, V].
	return element.Value.(*entry[K, V]).value, true
}

// Put stores value without growing beyond the configured limit.
func (cache *Cache[K, V]) Put(key K, value V) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.limit <= 0 {
		return
	}
	if element, exists := cache.entries[key]; exists {
		//nolint:forcetypeassert // List entries are created only as *entry[K, V].
		element.Value.(*entry[K, V]).value = value
		cache.order.MoveToFront(element)
		return
	}
	if len(cache.entries) >= cache.limit {
		if oldest := cache.order.Back(); oldest != nil {
			cache.order.Remove(oldest)
			//nolint:forcetypeassert // List entries are created only as *entry[K, V].
			delete(cache.entries, oldest.Value.(*entry[K, V]).key)
		}
	}
	cache.entries[key] = cache.order.PushFront(&entry[K, V]{key: key, value: value})
}

// Len reports the number of retained entries.
func (cache *Cache[K, V]) Len() int {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	return len(cache.entries)
}
