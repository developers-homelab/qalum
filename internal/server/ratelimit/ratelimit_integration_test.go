//go:build integration

package ratelimit

import (
	"testing"
	"time"
)

func TestLimiterWindowReset(t *testing.T) {
	l := New(1, 50*time.Millisecond)
	if !l.Allow("key1") {
		t.Fatal("first should be allowed")
	}
	if l.Allow("key1") {
		t.Fatal("second should be blocked")
	}
	time.Sleep(60 * time.Millisecond)
	if !l.Allow("key1") {
		t.Fatal("after window reset, should be allowed again")
	}
}

func TestLimiterCleanup(t *testing.T) {
	l := New(1, 50*time.Millisecond)
	l.Allow("expired-key")
	time.Sleep(60 * time.Millisecond)
	l.Cleanup()
	l.mu.Lock()
	if len(l.buckets) != 0 {
		t.Fatalf("expected 0 buckets after cleanup, got %d", len(l.buckets))
	}
	l.mu.Unlock()
}
