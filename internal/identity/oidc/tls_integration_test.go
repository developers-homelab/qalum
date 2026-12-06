//go:build integration

package oidc

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

// tlsIDP serves only a discovery document over a certificate no system root
// vouches for, which is the shape of a local or private-CA identity provider.
func tlsIDP(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                 srv.URL,
			"authorization_endpoint": srv.URL + "/auth",
			"token_endpoint":         srv.URL + "/token",
			"jwks_uri":               srv.URL + "/jwks",
		})
	}))
	t.Cleanup(srv.Close)
	ca := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))
	return srv, ca
}

func discover(t *testing.T, cfg ProviderConfig) error {
	t.Helper()
	_, err := NewManager([]ProviderConfig{cfg}).OIDCProvider(context.Background(), cfg.ID)
	return err
}

func TestProviderTLSTrust(t *testing.T) {
	srv, ca := tlsIDP(t)
	base := ProviderConfig{ID: "p", Issuer: srv.URL, ClientID: "c"}

	if err := discover(t, base); err == nil {
		t.Fatal("an IdP signed by an unknown CA must be refused by default")
	}

	withCA := base
	withCA.CAPEM = ca
	if err := discover(t, withCA); err != nil {
		t.Fatalf("a provider that trusts its CA must be reachable: %v", err)
	}

	skip := base
	skip.InsecureSkipVerify = true
	if err := discover(t, skip); err != nil {
		t.Fatalf("a provider that skips verification must be reachable: %v", err)
	}
}

func TestTrustSettingsDoNotLeakToOtherProviders(t *testing.T) {
	srv, _ := tlsIDP(t)
	m := NewManager([]ProviderConfig{
		{ID: "lax", Issuer: srv.URL, ClientID: "c", InsecureSkipVerify: true},
		{ID: "strict", Issuer: srv.URL, ClientID: "c"},
	})
	if _, err := m.OIDCProvider(context.Background(), "lax"); err != nil {
		t.Fatalf("lax: %v", err)
	}
	if _, err := m.OIDCProvider(context.Background(), "strict"); err == nil {
		t.Fatal("verification skipped for one provider must not apply to another")
	}
}

func TestReplaceDropsDiscoveryWhenTrustChanges(t *testing.T) {
	srv, _ := tlsIDP(t)
	cfg := ProviderConfig{ID: "p", Issuer: srv.URL, ClientID: "c", InsecureSkipVerify: true}
	m := NewManager([]ProviderConfig{cfg})
	if _, err := m.OIDCProvider(context.Background(), "p"); err != nil {
		t.Fatal(err)
	}
	cfg.InsecureSkipVerify = false
	m.Replace([]ProviderConfig{cfg})
	if _, err := m.OIDCProvider(context.Background(), "p"); err == nil {
		t.Fatal("turning verification back on must not keep serving the cached discovery")
	}
}

func TestOAuthConfigScopes(t *testing.T) {
	srv, ca := tlsIDP(t)
	for _, tc := range []struct {
		name   string
		scopes []string
		want   []string
	}{
		{"default", nil, []string{"openid", "profile", "email"}},
		{"listed", []string{"groups", "offline_access"}, []string{"openid", "groups", "offline_access"}},
		{"verbatim, openid kept where the user put it", []string{"profile", "openid", "urn:custom:groups"}, []string{"profile", "openid", "urn:custom:groups"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := NewManager([]ProviderConfig{{ID: "p", Issuer: srv.URL, ClientID: "c", CAPEM: ca, Scopes: tc.scopes}})
			cfg, err := m.OAuthConfig(m.ClientContext(context.Background(), "p"), "p", "https://x/cb")
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(cfg.Scopes, tc.want) {
				t.Fatalf("scopes = %v, want %v", cfg.Scopes, tc.want)
			}
		})
	}
}
