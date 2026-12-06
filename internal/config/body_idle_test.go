package config

import (
	"testing"
	"time"
)

// body_idle_test.go covers limits.requestBodyIdleTimeout: how long the server
// waits for the next piece of a request body before giving up on the caller.
//
// LIM-004's timer starts once the body has gone into the tunnel, so it does not
// bound a caller that stops sending halfway; behind a proxy whose read timeout
// is switched off -- reverse proxies often need readTimeout 0 for long
// uploads -- nothing else did, and such a caller held one of the tunnel's
// stream slots for as long as it kept the connection open.

func TestRequestBodyIdleTimeoutHasADefault(t *testing.T) {
	if got := Default().Limits.RequestBodyIdleTO; got != DefaultRequestBodyIdleTO {
		t.Errorf("Default() requestBodyIdleTimeout = %s, want %s", got, DefaultRequestBodyIdleTO)
	}
	if DefaultRequestBodyIdleTO != 60*time.Second {
		t.Errorf("DefaultRequestBodyIdleTO = %s, want 60s", DefaultRequestBodyIdleTO)
	}
	// An absent key is the default, not "no limit".
	cfg := &Config{}
	cfg.applyDefaults()
	if cfg.Limits.RequestBodyIdleTO != DefaultRequestBodyIdleTO {
		t.Errorf("requestBodyIdleTimeout = %s after applyDefaults, want %s", cfg.Limits.RequestBodyIdleTO, DefaultRequestBodyIdleTO)
	}
}

func TestRequestBodyIdleTimeoutIsSettableFromTheEnvironment(t *testing.T) {
	// CFG-005/CFG-007: a deployment without a config file sets it the same
	// way it sets every other key.
	if got := EnvName("limits.requestBodyIdleTimeout"); got != "QALUM__LIMITS__REQUEST_BODY_IDLE_TIMEOUT" {
		t.Fatalf("EnvName = %q", got)
	}
	cfg := Default()
	mustApply(t, cfg, env("QALUM__LIMITS__REQUEST_BODY_IDLE_TIMEOUT", "2m"))
	if cfg.Limits.RequestBodyIdleTO != 2*time.Minute {
		t.Errorf("requestBodyIdleTimeout = %s, want 2m", cfg.Limits.RequestBodyIdleTO)
	}
}

func TestNegativeRequestTimeoutsAreRefused(t *testing.T) {
	// A negative timeout fires at once: every upload, or every request, would
	// fail, and the operator would find out from the callers.
	for name, mutate := range map[string]func(*Config){
		"requestBodyIdleTimeout": func(c *Config) { c.Limits.RequestBodyIdleTO = -time.Second },
		"responseHeaderTimeout":  func(c *Config) { c.Limits.ResponseHeaderTO = -time.Second },
	} {
		cfg := Default()
		mutate(cfg)
		if err := cfg.Validate(); err == nil {
			t.Errorf("limits.%s accepted a negative duration", name)
		}
	}
}
