package httpx

import (
	"sync"
	"time"
)

type rateLimiter struct {
	mu   sync.Mutex
	hits map[string][]time.Time
}

func (r *rateLimiter) allow(ip string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	var recent []time.Time
	for _, t := range r.hits[ip] {
		if now.Sub(t) < time.Minute {
			recent = append(recent, t)
		}
	}
	if len(recent) >= 10 {
		r.hits[ip] = recent
		return false
	}
	r.hits[ip] = append(recent, now)
	return true
}

func lastColon(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == ':' {
			return i
		}
	}
	return -1
}
