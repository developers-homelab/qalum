package config

import (
	"strings"
	"testing"
)

func TestTheCacheURLIsAKeyEverySourceCanSet(t *testing.T) {
	found := false
	for _, k := range Keys() {
		if k == "cache.url" {
			found = true
		}
	}
	if !found {
		t.Fatal("Keys() does not list cache.url, so the environment and the command line cannot set it")
	}
	if got, want := EnvName("cache.url"), "QALUM__CACHE__URL"; got != want {
		t.Errorf("EnvName(cache.url) = %q, want %q", got, want)
	}
}

func TestAnEmptyCacheURLKeepsLoginStateInMemory(t *testing.T) {
	cfg := Default()
	if cfg.Cache.URL != "" {
		t.Fatalf("default cache.url = %q, want empty", cfg.Cache.URL)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestTheRedisURLFormsAreAccepted(t *testing.T) {
	for _, u := range []string{
		"redis://127.0.0.1:6379/0",
		"rediss://user:secret@cache.example.com:6380/2",
		"unix:///var/run/redis.sock",
	} {
		cfg := Default()
		cfg.Cache.URL = u
		if err := cfg.Validate(); err != nil {
			t.Errorf("Validate(%q): %v", u, err)
		}
	}
}

func TestACacheURLWithAnotherSchemeIsRefusedWithoutItsPassword(t *testing.T) {
	cfg := Default()
	cfg.Cache.URL = "http://qalum:hunter2@cache.example.com:6379"
	err := cfg.Validate()
	if err == nil {
		t.Fatal("Validate accepted an http:// cache URL")
	}
	if !strings.Contains(err.Error(), "cache.url") {
		t.Errorf("err = %v, want it to name cache.url", err)
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Errorf("err = %v, echoes the password", err)
	}
}

func TestAnUnparseableCacheURLIsNotEchoed(t *testing.T) {
	cfg := Default()
	cfg.Cache.URL = "redis://qalum:hunter2@[::1"
	err := cfg.Validate()
	if err == nil {
		t.Fatal("Validate accepted an unparseable cache URL")
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Errorf("err = %v, echoes the password", err)
	}
	if got := RedactedCacheURL("redis://qalum:hunter2@[::1"); strings.Contains(got, "hunter2") {
		t.Errorf("RedactedCacheURL = %q, echoes the password", got)
	}
}

func TestTheCacheURLIsShownWithoutAnyUserInformation(t *testing.T) {
	for in, want := range map[string]string{
		"redis://qalum:hunter2@cache.example.com:6379/1": "redis://cache.example.com:6379/1",
		"redis://hunter2@cache.example.com:6379":         "redis://cache.example.com:6379",
		"rediss://:hunter2@cache.example.com":            "rediss://cache.example.com",
		"unix:///var/run/redis.sock":                     "unix:///var/run/redis.sock",
		"hunter2":                                        "(not a cache URL)",
		"http://hunter2@x":                               "(not a cache URL)",
	} {
		if got := RedactedCacheURL(in); got != want {
			t.Errorf("RedactedCacheURL(%q) = %q, want %q", in, got, want)
		}
	}
}
