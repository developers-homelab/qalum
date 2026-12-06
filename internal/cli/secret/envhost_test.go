package secret

import (
	"errors"
	"strings"
	"testing"
)

// envhost_test.go covers AUTH-092..094: QALUM_TOKEN is usable only for the
// server QALUM_HOST names.

func TestTheEnvironmentTokenIsReadForTheServerItNames(t *testing.T) {
	t.Setenv("QALUM_TOKEN", "tok-xyz")
	t.Setenv("QALUM_HOST", "https://any.example.com")
	if got, err := (EnvToken{}).Get("https://any.example.com"); err != nil || got != "tok-xyz" {
		t.Fatalf("Get = (%q, %v), want tok-xyz", got, err)
	}
}

func TestEnvTokenGetWhenUnset(t *testing.T) {
	t.Setenv("QALUM_TOKEN", "")
	if _, err := (EnvToken{}).Get("srv"); !errors.Is(err, ErrNoToken) {
		t.Fatalf("Get = %v, want ErrNoToken", err)
	}
}

func TestTheEnvironmentTokenGoesOnlyToTheServerItNames(t *testing.T) {
	// AUTH-092. The measured defect: with three servers configured and one
	// token exported, all three claimed to hold a credential and one of them
	// received the whole token on the wire. Exporting a development
	// credential for CI and then connecting to production by hand was enough
	// to send it there.
	t.Setenv("QALUM_TOKEN", "one-token")
	t.Setenv("QALUM_HOST", "https://work.example.com")
	b := EnvToken{}

	got, err := b.Get("https://work.example.com")
	if err != nil || got != "one-token" {
		t.Fatalf("Get(the named server) = (%q, %v), want the token", got, err)
	}
	if _, err := b.Get("https://staging.example.com"); !errors.Is(err, ErrTokenForAnotherHost) {
		t.Fatalf("Get(another server) = %v, want ErrTokenForAnotherHost", err)
	}
}

func TestATokenWithNoHostIsAnErrorRatherThanAGuess(t *testing.T) {
	// AUTH-093. Falling back to the current server would send the credential
	// to a server the user did not name -- the defect itself. Treating it as
	// unset would have CI lose its credential with nothing to explain why.
	t.Setenv("QALUM_TOKEN", "one-token")
	t.Setenv("QALUM_HOST", "")
	_, err := (EnvToken{}).Get("https://work.example.com")
	if !errors.Is(err, ErrTokenWithoutHost) {
		t.Fatalf("Get = %v, want ErrTokenWithoutHost", err)
	}
	if !strings.Contains(err.Error(), "QALUM_HOST") {
		t.Errorf("the error does not name the missing variable: %v", err)
	}
}

func TestHostsAreComparedAfterNormalisation(t *testing.T) {
	// AUTH-094: trailing slash, case, and the scheme's default port.
	t.Setenv("QALUM_TOKEN", "one-token")
	t.Setenv("QALUM_HOST", "https://Work.Example.com:443/")
	b := EnvToken{}

	for _, target := range []string{
		"https://work.example.com",
		"https://work.example.com/",
		"https://WORK.example.com:443",
		"work.example.com",
	} {
		if got, err := b.Get(target); err != nil || got != "one-token" {
			t.Errorf("Get(%q) = (%q, %v), want the token", target, got, err)
		}
	}
	// A different port is a different server, not a formatting difference.
	if _, err := b.Get("https://work.example.com:8443"); err == nil {
		t.Error("a different port matched")
	}
}

func TestHostOfResolvesAConfiguredServerName(t *testing.T) {
	// Commands ask about the name a user gave a server; QALUM_HOST is an
	// address. Without the resolver the two never match.
	t.Setenv("QALUM_TOKEN", "one-token")
	t.Setenv("QALUM_HOST", "https://work.example.com")
	b := EnvToken{HostOf: func(name string) (string, bool) {
		return map[string]string{"work": "https://work.example.com"}[name], name == "work"
	}}
	if got, err := b.Get("work"); err != nil || got != "one-token" {
		t.Fatalf("Get(work) = (%q, %v), want the token", got, err)
	}
}
