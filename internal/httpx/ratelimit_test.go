package httpx

import (
	"fmt"
	"testing"
	"time"
)

func TestRateLimiterCapacityAndPruning(t *testing.T) {
	r := &rateLimiter{hits: make(map[string][]time.Time)}
	for i := 0; i < maxRateLimitIPs; i++ {
		if !r.allow(fmt.Sprintf("ip-%d", i)) {
			t.Fatalf("rejected %d", i)
		}
	}
	if r.allow("new-ip") {
		t.Fatal("unbounded IP map")
	}
	if len(r.hits) != maxRateLimitIPs {
		t.Fatalf("map has %d entries", len(r.hits))
	}
	r.hits["ip-0"] = []time.Time{time.Now().Add(-2 * time.Minute)}
	if !r.allow("new-ip") {
		t.Fatal("expired key not pruned")
	}
	if _, exists := r.hits["ip-0"]; exists {
		t.Fatal("expired key remains")
	}
}
