package config

import (
	"strings"
	"testing"
	"time"
)

// console_test.go covers the v0.2 console keys: their defaults, the bounds
// CFG-003 refuses at startup, and their presence in the override surface so
// each is settable from the file, the environment and the command line
// (CFG-005..CFG-014).

func TestConsoleDefaults(t *testing.T) {
	cfg := Default()
	if !cfg.Console.ConsoleEnabled() {
		t.Error("the console is off by default; v0.2 ships it on")
	}
	for name, pair := range map[string][2]time.Duration{
		"accessTokenTTL": {cfg.Console.AccessTokenTTL, DefaultConsoleAccessTTL},
		"sessionTTL":     {cfg.Console.SessionTTL, DefaultConsoleSessionTTL},
		"idleTimeout":    {cfg.Console.IdleTimeout, DefaultConsoleIdleTimeout},
		"pollInterval":   {cfg.Console.PollInterval, DefaultConsolePoll},
	} {
		if pair[0] != pair[1] {
			t.Errorf("console.%s = %s, want %s", name, pair[0], pair[1])
		}
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("the default configuration does not validate: %v", err)
	}
}

func TestConsoleEnabledIsExplicitlyDisableable(t *testing.T) {
	// A pointer, so an operator writing `enabled: false` is distinguishable
	// from an absent section that means "the default".
	off := false
	cfg := Default()
	cfg.Console.Enabled = &off
	if cfg.Console.ConsoleEnabled() {
		t.Fatal("console.enabled false was ignored")
	}
	var absent *ConsoleConfig
	if !absent.ConsoleEnabled() {
		t.Fatal("an absent console section should default to on")
	}
}

// CN-010: the access token is the one credential the server cannot withdraw
// mid-life, so its lifetime has a ceiling rather than a suggestion.
func TestConsoleAccessTokenTTLIsCapped(t *testing.T) {
	cfg := Default()
	cfg.Console.AccessTokenTTL = MaxConsoleAccessTTL
	if err := cfg.Validate(); err != nil {
		t.Fatalf("accessTokenTTL at the maximum was refused: %v", err)
	}

	cfg.Console.AccessTokenTTL = MaxConsoleAccessTTL + time.Minute
	err := cfg.Validate()
	if err == nil {
		t.Fatal("an accessTokenTTL above the maximum was accepted")
	}
	// CFG-003 asks for actionable errors: the message must name the key and
	// the limit, or the operator is left guessing which value was rejected.
	for _, want := range []string{"console.accessTokenTTL", MaxConsoleAccessTTL.String(), "CN-010"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
}

func TestConsoleAccessTokenMayNotOutliveItsSession(t *testing.T) {
	cfg := Default()
	cfg.Console.SessionTTL = time.Minute
	cfg.Console.AccessTokenTTL = 10 * time.Minute
	err := cfg.Validate()
	if err == nil {
		t.Fatal("an access token longer than the session that issues it was accepted")
	}
	if !strings.Contains(err.Error(), "console.sessionTTL") {
		t.Errorf("error %q does not name the conflicting key", err)
	}
}

func TestConsolePollIntervalHasAFloor(t *testing.T) {
	cfg := Default()
	cfg.Console.PollInterval = MinConsolePoll / 2
	err := cfg.Validate()
	if err == nil {
		t.Fatal("a sub-second poll interval was accepted; the console would be a load generator")
	}
	if !strings.Contains(err.Error(), "console.pollInterval") {
		t.Errorf("error %q does not name the key", err)
	}

	cfg.Console.PollInterval = MinConsolePoll
	if err := cfg.Validate(); err != nil {
		t.Fatalf("the minimum poll interval was refused: %v", err)
	}
}

func TestConsoleRefusesNegativeDurations(t *testing.T) {
	for name, mutate := range map[string]func(*Config){
		"accessTokenTTL": func(c *Config) { c.Console.AccessTokenTTL = -time.Second },
		"sessionTTL":     func(c *Config) { c.Console.SessionTTL = -time.Second },
		"idleTimeout":    func(c *Config) { c.Console.IdleTimeout = -time.Second },
	} {
		cfg := Default()
		mutate(cfg)
		if err := cfg.Validate(); err == nil {
			t.Errorf("console.%s accepted a negative duration", name)
		}
	}
}

// A zero value from an absent key is filled by applyDefaults, not treated as
// "no expiry": a session that never expires is not what leaving a line out of
// a config file means.
func TestAbsentConsoleKeysTakeTheirDefaults(t *testing.T) {
	cfg := &Config{}
	cfg.applyDefaults()
	if cfg.Console.AccessTokenTTL != DefaultConsoleAccessTTL {
		t.Errorf("accessTokenTTL = %s, want %s", cfg.Console.AccessTokenTTL, DefaultConsoleAccessTTL)
	}
	if cfg.Console.SessionTTL != DefaultConsoleSessionTTL {
		t.Errorf("sessionTTL = %s, want %s", cfg.Console.SessionTTL, DefaultConsoleSessionTTL)
	}
	if cfg.Console.IdleTimeout != DefaultConsoleIdleTimeout {
		t.Errorf("idleTimeout = %s, want %s", cfg.Console.IdleTimeout, DefaultConsoleIdleTimeout)
	}
	if cfg.Console.PollInterval != DefaultConsolePoll {
		t.Errorf("pollInterval = %s, want %s", cfg.Console.PollInterval, DefaultConsolePoll)
	}
}

// CFG-005/CFG-006: every key is settable from every source, and the names are
// derived from the schema rather than a table, so this test only has to assert
// the keys exist and spell out as documented.
func TestConsoleKeysAreInTheOverrideSurface(t *testing.T) {
	index := map[string]bool{}
	for _, k := range Keys() {
		index[k] = true
	}
	for _, want := range []string{
		"console.enabled",
		"console.accessTokenTTL",
		"console.sessionTTL",
		"console.idleTimeout",
		"console.pollInterval",
	} {
		if !index[want] {
			t.Errorf("Keys() is missing %q", want)
		}
	}
	if got := EnvName("console.accessTokenTTL"); got != "QALUM__CONSOLE__ACCESS_TOKEN_TTL" {
		t.Errorf("EnvName(console.accessTokenTTL) = %q, want QALUM__CONSOLE__ACCESS_TOKEN_TTL", got)
	}
	if got := EnvName("console.pollInterval"); got != "QALUM__CONSOLE__POLL_INTERVAL" {
		t.Errorf("EnvName(console.pollInterval) = %q, want QALUM__CONSOLE__POLL_INTERVAL", got)
	}
}
