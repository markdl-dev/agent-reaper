package dashboard

import (
	"context"
	"sync"
	"time"
)

// Collection bounds (research R8).
const reuseWindow = 5 * time.Second

// collectionLimit bounds each collection, below the 30 s write timeout (a
// variable only so tests can shorten it).
var collectionLimit = 20 * time.Second

// cache is one data kind's shared collection (FR-053, FR-054): a request
// reuses a result younger than ttl, joins the collection in flight, or starts
// one. At most one collection runs at a time. Each collection runs under a
// context derived from the server's base context with its own time limit,
// not from any request, so a client that gives up never cancels the
// collection other requests wait for. Errors are returned to the requests
// that waited for them and never reused.
type cache[T any] struct {
	base  context.Context
	ttl   time.Duration
	limit time.Duration
	now   func() time.Time
	fetch func(context.Context) (T, error)

	mu     sync.Mutex
	val    T
	at     time.Time
	ok     bool
	flight *flight[T]
}

type flight[T any] struct {
	done chan struct{}
	val  T
	at   time.Time
	err  error
}

func newCache[T any](base context.Context, ttl, limit time.Duration, now func() time.Time, fetch func(context.Context) (T, error)) *cache[T] {
	return &cache[T]{base: base, ttl: ttl, limit: limit, now: now, fetch: fetch}
}

// get returns the shared result and its collection time.
func (c *cache[T]) get(ctx context.Context) (T, time.Time, error) {
	c.mu.Lock()
	if c.ok && c.now().Sub(c.at) < c.ttl {
		v, at := c.val, c.at
		c.mu.Unlock()
		return v, at, nil
	}
	f := c.flight
	if f == nil {
		f = &flight[T]{done: make(chan struct{})}
		c.flight = f
		go c.run(f)
	}
	c.mu.Unlock()
	select {
	case <-f.done:
		return f.val, f.at, f.err
	case <-ctx.Done():
		var zero T
		return zero, time.Time{}, ctx.Err()
	}
}

func (c *cache[T]) run(f *flight[T]) {
	ctx, cancel := context.WithTimeout(c.base, c.limit)
	defer cancel()
	v, err := c.fetch(ctx)
	at := c.now()
	c.mu.Lock()
	f.val, f.at, f.err = v, at, err
	if err == nil {
		c.val, c.at, c.ok = v, at, true
	}
	c.flight = nil
	c.mu.Unlock()
	close(f.done)
}
