package server

import (
	"context"
	"testing"
	"time"
)

// --- WS-003/WS-004/CLI-001: liveness ---

func TestDefaultLivenessParametersMatchTheSpec(t *testing.T) {
	// §10.1: 30 s ping interval (WS-003), 10 s pong timeout (CLI-001), 3
	// missed pongs before close (WS-004).
	h := newControlChannelHandler(ControlChannelOptions{Auth: &stubAuth{}}).(*controlChannelHandler)
	if h.opts.KeepaliveEvery != 30*time.Second {
		t.Errorf("keepalive interval = %v, want 30s (WS-003)", h.opts.KeepaliveEvery)
	}
	if h.opts.PongTimeout != 10*time.Second {
		t.Errorf("pong timeout = %v, want 10s (CLI-001)", h.opts.PongTimeout)
	}
	if h.opts.MissedPongsMax != 3 {
		t.Errorf("missed pongs before close = %d, want 3 (WS-004)", h.opts.MissedPongsMax)
	}
}

// --- WS-006 pattern matching ---

func TestOriginAllowedExactMatches(t *testing.T) {
	allowed := []string{"https://control.example.com", "https://admin.example.com"}
	for origin, want := range map[string]bool{
		"https://control.example.com": true,
		"https://admin.example.com":   true,
		"https://evil.example.com":    false,
		"http://control.example.com":  false, // scheme is part of the origin
		"":                            false,
	} {
		if got := originAllowed(origin, allowed); got != want {
			t.Errorf("originAllowed(%q) = %v, want %v", origin, got, want)
		}
	}
}

func TestOriginAllowedWithAnEmptyAllowlist(t *testing.T) {
	if originAllowed("https://control.example.com", nil) {
		t.Fatal("an empty allowlist admitted an origin")
	}
}

func TestOriginWildcardMatchesOneLabel(t *testing.T) {
	allowed := []string{"https://*.example.com"}
	for origin, want := range map[string]bool{
		"https://control.example.com": true,
		"https://admin.example.com":   true,
		"https://example.com":         false, // the bare domain is not a match
		"http://control.example.com":  false, // scheme must still match
		"https://evil.example.org":    false,
	} {
		if got := originAllowed(origin, allowed); got != want {
			t.Errorf("originAllowed(%q) against %q = %v, want %v", origin, allowed[0], got, want)
		}
	}
}

func TestOriginWildcardDoesNotSpanLabels(t *testing.T) {
	// The same reasoning as HM-004: a wildcard that spans labels admits
	// origins the operator did not intend, and origin checking is the only
	// browser-supplied signal WS-006 has.
	allowed := []string{"https://*.example.com"}
	if originAllowed("https://a.b.example.com", allowed) {
		t.Fatal("a wildcard origin pattern matched more than one label")
	}
}

func TestOriginPatternsArePassedThrough(t *testing.T) {
	got := originPatterns([]string{"https://control.example.com", "https://*.example.com"})
	if len(got) != 2 {
		t.Fatalf("originPatterns = %v, want both entries", got)
	}
}

func TestGlobMatch(t *testing.T) {
	for name, tc := range map[string]struct {
		pattern, s string
		want       bool
	}{
		"exact":            {"example.com", "example.com", true},
		"mismatch":         {"example.com", "other.com", false},
		"empty pattern":    {"", "example.com", false},
		"label wildcard":   {"*.example.com", "a.example.com", true},
		"bare domain":      {"*.example.com", "example.com", false},
		"prefix wildcard":  {"api*", "api-v2", true},
		"prefix no match":  {"api*", "web-v2", false},
		"prefix exact len": {"api*", "api", false},
	} {
		if got := globMatch(tc.pattern, tc.s); got != tc.want {
			t.Errorf("%s: globMatch(%q,%q) = %v, want %v", name, tc.pattern, tc.s, got, tc.want)
		}
	}
}

func TestIsClosedErr(t *testing.T) {
	if !isClosedErr(nil) {
		t.Error("isClosedErr(nil) = false, want true")
	}
	if isClosedErr(context.DeadlineExceeded) {
		t.Error("a deadline error was reported as a normal close")
	}
}
