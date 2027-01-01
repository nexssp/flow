package runner

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"
)

// TestGeneratedMemoryCacheLayerExpiryRace hammers Get/Set around TTL
// expiry. Run with -race: a fresh entry must never be deleted by a
// concurrent expiry sweep of the previous entry under the same key.
func TestGeneratedMemoryCacheLayerExpiryRace(t *testing.T) {
	layer := newGeneratedMemoryCacheLayer()
	ctx := context.Background()
	key := "hot"
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := range 500 {
				_ = layer.Set(ctx, key, fmt.Sprintf("g%d-i%d", g, i), time.Millisecond)
				_, _, _ = layer.Get(ctx, key)
			}
		}(g)
	}
	wg.Wait()

	// A fresh long-lived entry must survive concurrent reads.
	if err := layer.Set(ctx, key, "fresh", time.Hour); err != nil {
		t.Fatalf("Set fresh: %v", err)
	}
	var readers sync.WaitGroup
	for range 16 {
		readers.Go(func() {
			for range 200 {
				val, hit, err := layer.Get(ctx, key)
				if err != nil {
					t.Errorf("Get: %v", err)
					return
				}
				if !hit || val != "fresh" {
					t.Errorf("Get = %v hit=%v, want fresh", val, hit)
					return
				}
			}
		})
	}
	readers.Wait()
}

func TestGeneratedMemoryCacheLayerBounded(t *testing.T) {
	layer := newGeneratedMemoryCacheLayer()
	ctx := context.Background()
	for i := range generatedCacheCapacity + 100 {
		if err := layer.Set(ctx, fmt.Sprintf("key-%d", i), i, time.Hour); err != nil {
			t.Fatalf("Set %d: %v", i, err)
		}
	}
	layer.mu.RLock()
	size := len(layer.m)
	layer.mu.RUnlock()
	if size > generatedCacheCapacity {
		t.Fatalf("entries = %d, want <= capacity %d", size, generatedCacheCapacity)
	}
}
