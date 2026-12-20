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
	if token == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e := &c.entries[c.next]
	e.token, e.id, e.etag, e.start = token, id, etag, start
	e.remaining = remaining
	e.expires = time.Now().Add(15 * time.Minute)
	c.next = (c.next + 1) % len(c.entries)
}

func (c *resumeCache) validLocked(e *struct {
	token, id, etag string
	start           int64
	remaining       int
	expires         time.Time
}, token, id, etag string, start int64) bool {
	return e.token == token && e.id == id && e.etag == etag &&
		start >= e.start && time.Now().Before(e.expires)
}

// check validates a continuation without consuming it, so an invalid request
// never takes a queue slot or a download quota unit.
func (c *resumeCache) check(token, id, etag string, start int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.entries {
		e := &c.entries[i]
		if c.validLocked(e, token, id, etag, start) {
			return true
		}
	}
	return false
}

// consume atomically only once admitted. Same-offset continuation is allowed
// (including offset 0 after an interrupted record); moving backwards is not.
// A queued retry must keep its token.
func (c *resumeCache) consume(token, id, etag string, start int64) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.entries {
		e := &c.entries[i]
		if c.validLocked(e, token, id, etag, start) {
			e.token = ""
			return e.remaining - 1
		}
	}
	return -1
}
