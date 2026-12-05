package dashboard

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// T011 — the shared page-data cache (FR-053, FR-054; research R8).
func TestCacheSingleFlight(t *testing.T) {
	c := newClock()
	var mu sync.Mutex
	var calls, running, maxRunning atomic.Int32
	release := make(chan struct{})
	cache := newCache(context.Background(), 5*time.Second, 20*time.Second, func() time.Time { mu.Lock(); defer mu.Unlock(); return c.now() },
		func(ctx context.Context) (int, error) {
			n := running.Add(1)
			for {
				m := maxRunning.Load()
				if n <= m || maxRunning.CompareAndSwap(m, n) {
					break
				}
			}
			defer running.Add(-1)
			<-release
			return int(calls.Add(1)), nil
		})
	var wg sync.WaitGroup
	results := make([]int, 50)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			v, _, err := cache.get(context.Background())
			if err != nil {
				t.Error(err)
			}
			results[i] = v
		}(i)
	}
	time.Sleep(100 * time.Millisecond)
	close(release)
	wg.Wait()
	if calls.Load() != 1 || maxRunning.Load() != 1 {
		t.Fatalf("50 concurrent requests ran %d collections (max %d at once)", calls.Load(), maxRunning.Load())
	}
	for _, v := range results {
		if v != 1 {
			t.Fatalf("a request got another collection's result: %v", results)
		}
	}
	// Reused within 5 s, refreshed after.
	mu.Lock()
	c.advance(4 * time.Second)
	mu.Unlock()
	if v, _, _ := cache.get(context.Background()); v != 1 || calls.Load() != 1 {
		t.Fatalf("not reused within 5 s: %d calls", calls.Load())
	}
	mu.Lock()
	c.advance(2 * time.Second)
	mu.Unlock()
	if v, _, _ := cache.get(context.Background()); v != 2 {
		t.Fatalf("not refreshed after 5 s: got %d", v)
	}
}

func TestCacheErrorsNotCached(t *testing.T) {
	c := newClock()
	var calls atomic.Int32
	cache := newCache(context.Background(), 5*time.Second, 20*time.Second, c.now, func(ctx context.Context) (string, error) {
		if calls.Add(1) == 1 {
			return "", errors.New("collector failed")
		}
		return "ok", nil
	})
	if _, _, err := cache.get(context.Background()); err == nil {
		t.Fatal("error swallowed")
	}
	v, at, err := cache.get(context.Background())
	if err != nil || v != "ok" || calls.Load() != 2 {
		t.Fatalf("error was cached as a result: %q %v (%d calls)", v, err, calls.Load())
	}
	if !at.Equal(c.now()) {
		t.Fatalf("collection time %v", at)
	}
}

// A request that gives up does not cancel the collection other requests wait
// for; the collection has its own time limit.
func TestCacheCollectionOutlivesRequestButIsBounded(t *testing.T) {
	c := newClock()
	started := make(chan struct{})
	cache := newCache(context.Background(), 5*time.Second, 300*time.Millisecond, c.now, func(ctx context.Context) (int, error) {
		close(started)
		<-ctx.Done() // a stuck collector: only the cache's own limit ends it
		return 0, ctx.Err()
	})
	reqCtx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, _, err := cache.get(reqCtx); done <- err }()
	<-started
	waiter := make(chan error, 1)
	go func() { _, _, err := cache.get(context.Background()); waiter <- err }()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled request: %v", err)
	}
	select {
	case err := <-waiter:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("waiter got %v, want the collection's own deadline", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("collection not bounded by its own limit")
	}
}
