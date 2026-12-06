package oidc

import (
	"context"
	"sort"
	"strings"
	"testing"
)

// An issuer that cannot be discovered has to be an error, not a config with
// an empty endpoint.
//
// This test previously asserted the opposite -- that OAuthConfig succeeded and
// left AuthURL empty -- which is why the behaviour looked deliberate. It is
// not usable: oauth2.AuthCodeURL on an empty endpoint produces a *relative*
// URL, so the caller redirects the browser to a path on its own host. A QC run
// hit exactly that: the console 302'd to /v1/console/auth/oidc/, the user got a
// bare 404, and the real cause (a discovery document naming a different issuer)
// appeared nowhere.
func TestOAuthConfigRefusesAnUndiscoverableIssuer(t *testing.T) {
	m := NewManager([]ProviderConfig{{
		ID:       "dead",
		Issuer:   "http://127.0.0.1:1/nowhere",
		ClientID: "qalum",
	}})
	_, err := m.OAuthConfig(context.Background(), "dead", "https://x/callback")
	if err == nil {
		t.Fatal("OAuthConfig succeeded for an issuer that cannot be reached")
	}
	// The message has to name the provider, because a deployment may have
	// several and the log line is all the operator gets.
	if !strings.Contains(err.Error(), "dead") {
		t.Errorf("error %q does not name the provider", err)
	}
}

// --- ID-045: JWKS refresh rate limiting ---

func TestCanRefreshIsRateLimited(t *testing.T) {
	// ID-045: an unthrottled refresh-on-unknown-kid is a denial-of-service
	// path against both QALUM and the provider.
	m := NewManager([]ProviderConfig{{ID: "test", Issuer: "https://x", ClientID: "c"}})
	if !m.CanRefresh("test") {
		t.Fatal("first refresh refused")
	}
	if m.CanRefresh("test") {
		t.Fatal("second immediate refresh allowed; refresh is not rate limited")
	}
}

func TestCanRefreshIsPerProvider(t *testing.T) {
	// One provider's refresh budget must not throttle another's.
	m := NewManager([]ProviderConfig{
		{ID: "a", Issuer: "https://a", ClientID: "c"},
		{ID: "b", Issuer: "https://b", ClientID: "c"},
	})
	if !m.CanRefresh("a") {
		t.Fatal("provider a first refresh refused")
	}
	if !m.CanRefresh("b") {
		t.Fatal("provider b throttled by provider a's refresh")
	}
}

func TestDefaultRefreshIntervalIsBounded(t *testing.T) {
	m := NewManager(nil)
	if m.minRefresh <= 0 {
		t.Fatalf("minRefresh = %v, want a positive bound", m.minRefresh)
	}
}

// --- provider registry ---

func TestGetReturnsConfiguredProvider(t *testing.T) {
	m := NewManager([]ProviderConfig{
		{ID: "keycloak", Issuer: "https://kc.example.com/realms/main", ClientID: "qalum"},
	})
	p, ok := m.Get("keycloak")
	if !ok {
		t.Fatal("Get missed a configured provider")
	}
	if p.Issuer != "https://kc.example.com/realms/main" {
		t.Fatalf("issuer = %q", p.Issuer)
	}
	if _, ok := m.Get("absent"); ok {
		t.Fatal("Get returned an unconfigured provider")
	}
}

func TestGetDoesNotAliasAcrossProviders(t *testing.T) {
	// Providers are stored from a slice; taking the address of the loop
	// variable would make every entry the last one.
	m := NewManager([]ProviderConfig{
		{ID: "a", Issuer: "https://a.example.com", ClientID: "ca"},
		{ID: "b", Issuer: "https://b.example.com", ClientID: "cb"},
	})
	a, _ := m.Get("a")
	b, _ := m.Get("b")
	if a.Issuer == b.Issuer {
		t.Fatalf("providers alias the same config: %q", a.Issuer)
	}
	if a.Issuer != "https://a.example.com" || b.Issuer != "https://b.example.com" {
		t.Fatalf("a=%q b=%q", a.Issuer, b.Issuer)
	}
}

func TestListReturnsAllProviderIDs(t *testing.T) {
	// CD-004: the client asks the server which methods exist; it must not
	// hardcode provider knowledge.
	m := NewManager([]ProviderConfig{
		{ID: "google", Issuer: "https://accounts.google.com", ClientID: "c"},
		{ID: "keycloak", Issuer: "https://kc.example.com", ClientID: "c"},
	})
	got := m.List()
	sort.Strings(got)
	if strings.Join(got, ",") != "google,keycloak" {
		t.Fatalf("List = %v, want [google keycloak]", got)
	}
}

func TestListOnEmptyManager(t *testing.T) {
	if got := NewManager(nil).List(); len(got) != 0 {
		t.Fatalf("List = %v, want empty", got)
	}
}

// --- AUTH-021: the login page names each provider ---

func TestInfoUsesDisplayLabelWhenPresent(t *testing.T) {
	m := NewManager([]ProviderConfig{{
		ID:     "keycloak",
		Issuer: "https://kc.example.com",
		Labels: map[string]string{"display": "Company SSO"},
	}})
	info, ok := m.Info("keycloak")
	if !ok {
		t.Fatal("Info missed a configured provider")
	}
	if info.Label != "Company SSO" {
		t.Fatalf("label = %q, want Company SSO", info.Label)
	}
	if info.ID != "keycloak" || info.Issuer != "https://kc.example.com" {
		t.Fatalf("info = %+v", info)
	}
}

func TestInfoFallsBackToIDWhenNoLabel(t *testing.T) {
	m := NewManager([]ProviderConfig{
		{ID: "google", Issuer: "https://accounts.google.com"},
		{ID: "empty-label", Issuer: "https://x", Labels: map[string]string{"display": ""}},
	})
	for _, id := range []string{"google", "empty-label"} {
		info, ok := m.Info(id)
		if !ok {
			t.Fatalf("Info(%s) missed", id)
		}
		if info.Label != id {
			t.Fatalf("Info(%s).Label = %q, want %q", id, info.Label, id)
		}
	}
}

func TestInfoUnknownProvider(t *testing.T) {
	m := NewManager(nil)
	if _, ok := m.Info("absent"); ok {
		t.Fatal("Info returned an unconfigured provider")
	}
}
