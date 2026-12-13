package httpx

import (
	"sync"
	"time"
)

type rateLimiter struct {
	mu   sync.Mutex
	hits map[string][]time.Time
}

const maxRateLimitIPs = 10000

func (r *rateLimiter) allow(ip string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	// Prune all expired keys when capacity is reached, then refuse previously
	// unseen IPs if the map is still full. Existing clients retain their quota.
	if _, exists := r.hits[ip]; !exists && len(r.hits) >= maxRateLimitIPs {
		for key, timestamps := range r.hits {
			if len(timestamps) == 0 || now.Sub(timestamps[len(timestamps)-1]) >= time.Minute {
				delete(r.hits, key)
			}
		}
		if len(r.hits) >= maxRateLimitIPs {
			return false
		}
	}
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
