package projection

import (
	"container/list"
	"sync"
)

// boundedLRU is a small concurrency-safe LRU used by the projection evaluator.
// It keeps the cache useful after reaching its bound: adding an entry evicts
// the least recently used one instead of permanently disabling retention.
type boundedLRU[K comparable, V any] struct {
	mu      sync.Mutex
	limit   int
	order   list.List
	entries map[K]*list.Element
}

type boundedLRUEntry[K comparable, V any] struct {
	key   K
	value V
}

func newBoundedLRU[K comparable, V any](limit int) *boundedLRU[K, V] {
	return &boundedLRU[K, V]{
		limit:   limit,
		entries: make(map[K]*list.Element, limit),
	}
}

func (cache *boundedLRU[K, V]) Get(key K) (V, bool) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	var zero V
	element, exists := cache.entries[key]
	if !exists {
		return zero, false
	}
	cache.order.MoveToFront(element)
	entry, ok := element.Value.(*boundedLRUEntry[K, V])
	if !ok {
		cache.order.Remove(element)
		delete(cache.entries, key)
		return zero, false
	}
	return entry.value, true
}

func (cache *boundedLRU[K, V]) Put(key K, value V) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.limit <= 0 {
		return
	}
	if element, exists := cache.entries[key]; exists {
		entry, ok := element.Value.(*boundedLRUEntry[K, V])
		if !ok {
			cache.order.Remove(element)
			delete(cache.entries, key)
		} else {
			entry.value = value
			cache.order.MoveToFront(element)
			return
		}
	}
	if len(cache.entries) >= cache.limit {
		oldest := cache.order.Back()
		if oldest != nil {
			cache.order.Remove(oldest)
			if entry, ok := oldest.Value.(*boundedLRUEntry[K, V]); ok {
				delete(cache.entries, entry.key)
			}
		}
	}
	cache.entries[key] = cache.order.PushFront(&boundedLRUEntry[K, V]{key: key, value: value})
}

func (cache *boundedLRU[K, V]) Len() int {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	return len(cache.entries)
}
