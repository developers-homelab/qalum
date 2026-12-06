// Package ratelimit implements per-identity and per-tunnel_rate limiting
// (SEC-007). Limits are keyed on the trusted client address (TP-014: only
// metadata originating from a trusted hop may influence rate-limit keys).
// The client cannot forge this value when behind a trusted proxy chain.
package ratelimit

import (
	"sync"
	"time"
)

// Limiter is a windowed per-key counter. Each key (identity or tunnel prefix)
// gets its own windowed counter. Keys are derived from the trusted client
// address so a client behind a NAT'd proxy is limited by its real address,
// not the proxy's address.
type Limiter struct {
	mu        sync.Mutex
	buckets   map[string]*bucket
	maxPerWin int
	windowLen time.Duration
}

type bucket struct {
	count   int
	resetAt time.Time
}

// New creates a Limiter with the given max per window and window length.
func New(maxPerWin int, windowLen time.Duration) *Limiter {
	return &Limiter{
		buckets:   map[string]*bucket{},
		maxPerWin: maxPerWin,
		windowLen: windowLen,
	}
}

// Allow reports whether the key is within the rate limit. It increments the
// counter atomically. When the window expires, the counter resets.
func (l *Limiter) Allow(key string) bool {
	if l == nil || key == "" {
		return true // no key, no limit
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{count: 0, resetAt: now.Add(l.windowLen)}
		l.buckets[key] = b
	}
	if now.After(b.resetAt) {
		b.count = 0
		b.resetAt = now.Add(l.windowLen)
	}
	b.count++
	return b.count <= l.maxPerWin
}

// Cleanup removes expired buckets (call periodically to prevent unbounded growth).
func (l *Limiter) Cleanup() {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	for k, b := range l.buckets {
		if now.After(b.resetAt) {
			delete(l.buckets, k)
		}
	}
}
