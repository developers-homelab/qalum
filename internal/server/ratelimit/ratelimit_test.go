package ratelimit

import (
	"testing"
	"time"
)

func TestLimiterAllowsWithinLimit(t *testing.T) {
	l := New(3, time.Minute)
	for i := 0; i < 3; i++ {
		if !l.Allow("key1") {
			t.Fatalf("attempt %d should be allowed", i+1)
		}
	}
}

func TestLimiterBlocksOverLimit(t *testing.T) {
	l := New(2, time.Minute)
	l.Allow("key1")
	l.Allow("key1")
	if l.Allow("key1") {
		t.Fatal("third attempt should be blocked")
	}
}

func TestLimiterDifferentKeysIndependent(t *testing.T) {
	l := New(1, time.Minute)
	if !l.Allow("a") {
		t.Fatal("key a first should be allowed")
	}
	if l.Allow("a") {
		t.Fatal("key a second should be blocked")
	}
	if !l.Allow("b") {
		t.Fatal("key b first should be allowed (independent)")
	}
}

func TestLimiterNilAllowsAll(t *testing.T) {
	var l *Limiter
	if !l.Allow("key1") {
		t.Fatal("nil limiter should allow all")
	}
}

func TestLimiterEmptyKeyAllowsAll(t *testing.T) {
	l := New(0, time.Minute)
	if !l.Allow("") {
		t.Fatal("empty key should always be allowed")
	}
}
