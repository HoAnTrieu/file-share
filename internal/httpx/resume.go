package httpx

import (
	"sync"
	"time"
)

// A continuation is separate from a live queue slot. Keep a bounded window
// after the handler returns: a proxy can disconnect after buffering the body.
type resumeCache struct {
	mu      sync.Mutex
	next    int
	entries [1024]struct {
		token, id, etag string
		start           int64
		remaining       int
		expires         time.Time
	}
}

func (c *resumeCache) save(token, id, etag string, start int64, remaining int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := &c.entries[c.next]
	e.token, e.id, e.etag, e.start = token, id, etag, start
	e.remaining = remaining
	e.expires = time.Now().Add(15 * time.Minute)
	c.next = (c.next + 1) % len(c.entries)
}

// Consume atomically only once admitted. A queued retry must keep its token.
func (c *resumeCache) consume(token, id, etag string, start int64) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.entries {
		e := &c.entries[i]
		if e.token == token && e.id == id && e.etag == etag && start > e.start && time.Now().Before(e.expires) {
			e.token = ""
			return e.remaining - 1
		}
	}
	return -1
}
