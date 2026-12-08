package crashdash

import (
	"sync"
	"time"
)

// RateLimiter is a small in-memory fixed-window limiter, good enough for one process.
// Counters reset on restart; account lockout (what matters for brute force) is in the database.
type RateLimiter struct {
	mu     sync.Mutex
	limit  int
	window time.Duration
	hits   map[string]*rlEntry
}

type rlEntry struct {
	count   int
	resetAt time.Time
}

func NewRateLimiter(limit int, window time.Duration) *RateLimiter {
	return &RateLimiter{limit: limit, window: window, hits: map[string]*rlEntry{}}
}

// Hit counts one hit. Returns 0 if allowed, otherwise seconds until the window resets.
func (r *RateLimiter) Hit(key string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	e := r.hits[key]
	if e == nil || !e.resetAt.After(now) {
		e = &rlEntry{resetAt: now.Add(r.window)}
		r.hits[key] = e
	}
	e.count++
	if len(r.hits) > 50_000 {
		for k, v := range r.hits {
			if !v.resetAt.After(now) {
				delete(r.hits, k)
			}
		}
	}
	if e.count > r.limit {
		return int(e.resetAt.Sub(now).Seconds()) + 1
	}
	return 0
}

// Reset clears a key.
func (r *RateLimiter) Reset(key string) {
	r.mu.Lock()
	delete(r.hits, key)
	r.mu.Unlock()
}
