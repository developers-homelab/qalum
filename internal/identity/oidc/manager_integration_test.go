//go:build integration

package oidc

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// --- ID-046: token validation ---

func TestVerifyAcceptsAValidToken(t *testing.T) {
	idp := newFakeIDP(t)
	m := managerFor(idp, "qalum")
	raw := idp.sign(t, idp.defaultClaims("qalum", "nonce-abc"))

	claims, err := m.Verify(context.Background(), "test", "nonce-abc", raw)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if claims.Issuer != idp.URL {
		t.Errorf("issuer = %q, want %q", claims.Issuer, idp.URL)
	}
	if claims.Subject != "user-123" {
		t.Errorf("subject = %q, want user-123", claims.Subject)
	}
	if claims.Email != "dev@example.com" {
		t.Errorf("email = %q, want dev@example.com", claims.Email)
	}
	if !claims.EmailVerified {
		t.Error("email_verified = false, want true")
	}
	if claims.Name != "Dev User" {
		t.Errorf("name = %q, want Dev User", claims.Name)
	}
}

func TestVerifyRejectsTokenSignedByAnotherKey(t *testing.T) {
	// The signature is what makes the token an assertion by the provider
	// rather than a string the client made up.
	idp := newFakeIDP(t)
	m := managerFor(idp, "qalum")

	attacker, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	// Signed by a key the IdP never published, but under the published kid.
	raw := idp.signWith(t, attacker, idp.kid, idp.defaultClaims("qalum", "nonce-abc"))

	if _, err := m.Verify(context.Background(), "test", "nonce-abc", raw); err == nil {
		t.Fatal("Verify accepted a token signed by an unpublished key")
	}
}

func TestVerifyRejectsUnknownKID(t *testing.T) {
	idp := newFakeIDP(t)
	m := managerFor(idp, "qalum")

	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	raw := idp.signWith(t, other, "some-other-kid", idp.defaultClaims("qalum", "nonce-abc"))

	if _, err := m.Verify(context.Background(), "test", "nonce-abc", raw); err == nil {
		t.Fatal("Verify accepted a token with an unknown kid")
	}
}

func TestVerifyRejectsExpiredToken(t *testing.T) {
	idp := newFakeIDP(t)
	m := managerFor(idp, "qalum")

	c := idp.defaultClaims("qalum", "nonce-abc")
	c.Expiry = time.Now().Add(-1 * time.Minute).Unix()
	c.IssuedAt = time.Now().Add(-10 * time.Minute).Unix()
	raw := idp.sign(t, c)

	if _, err := m.Verify(context.Background(), "test", "nonce-abc", raw); err == nil {
		t.Fatal("Verify accepted an expired token")
	}
}

func TestVerifyRejectsWrongAudience(t *testing.T) {
	// aud binds the token to this relying party. A token minted for another
	// client of the same IdP must not authenticate here.
	idp := newFakeIDP(t)
	m := managerFor(idp, "qalum")
	raw := idp.sign(t, idp.defaultClaims("some-other-client", "nonce-abc"))

	if _, err := m.Verify(context.Background(), "test", "nonce-abc", raw); err == nil {
		t.Fatal("Verify accepted a token issued for a different audience")
	}
}

func TestVerifyRejectsWrongIssuer(t *testing.T) {
	idp := newFakeIDP(t)
	m := managerFor(idp, "qalum")

	c := idp.defaultClaims("qalum", "nonce-abc")
	c.Issuer = "https://evil.example.com"
	raw := idp.sign(t, c)

	if _, err := m.Verify(context.Background(), "test", "nonce-abc", raw); err == nil {
		t.Fatal("Verify accepted a token with a foreign issuer")
	}
}

func TestVerifyRejectsNonceMismatch(t *testing.T) {
	// ID-046 names nonce alongside iss/aud/exp/signature. Without the check a
	// token minted for a different authorization would be accepted here.
	idp := newFakeIDP(t)
	m := managerFor(idp, "qalum")
	raw := idp.sign(t, idp.defaultClaims("qalum", "nonce-from-another-flow"))

	_, err := m.Verify(context.Background(), "test", "nonce-we-issued", raw)
	if err == nil {
		t.Fatal("Verify accepted a token whose nonce belongs to another authorization")
	}
	if !errors.Is(err, ErrNonceMismatch) {
		t.Fatalf("err = %v, want ErrNonceMismatch", err)
	}
}

func TestVerifyRejectsMissingNonceWhenOneWasIssued(t *testing.T) {
	idp := newFakeIDP(t)
	m := managerFor(idp, "qalum")

	c := idp.defaultClaims("qalum", "")
	raw := idp.sign(t, c)

	if _, err := m.Verify(context.Background(), "test", "nonce-we-issued", raw); !errors.Is(err, ErrNonceMismatch) {
		t.Fatalf("err = %v, want ErrNonceMismatch", err)
	}
}

func TestVerifyRejectsGarbageToken(t *testing.T) {
	idp := newFakeIDP(t)
	m := managerFor(idp, "qalum")

	for _, raw := range []string{"", "not-a-jwt", "a.b.c", strings.Repeat("x", 500)} {
		if _, err := m.Verify(context.Background(), "test", "n", raw); err == nil {
			t.Fatalf("Verify accepted a malformed token %q", raw)
		}
	}
}

func TestVerifyUnknownProviderRefuses(t *testing.T) {
	idp := newFakeIDP(t)
	m := managerFor(idp, "qalum")
	if _, err := m.Verify(context.Background(), "no-such-provider", "n", "tok"); err == nil {
		t.Fatal("Verify accepted an unknown provider id")
	}
}

func TestVerifyPropagatesEmailVerifiedFalse(t *testing.T) {
	// ID-011: email is display-only and grants nothing unless email_verified.
	// The verifier must report the claim faithfully so callers can enforce it.
	idp := newFakeIDP(t)
	m := managerFor(idp, "qalum")

	c := idp.defaultClaims("qalum", "n")
	unverified := false
	c.EmailVerified = &unverified
	raw := idp.sign(t, c)

	claims, err := m.Verify(context.Background(), "test", "n", raw)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if claims.EmailVerified {
		t.Fatal("email_verified reported true for an unverified token")
	}
}

func TestVerifyExposesRawClaimsForConditions(t *testing.T) {
	// ID-042 conditions are evaluated against arbitrary claims (e.g. hd), so
	// the raw claim set has to reach the caller.
	idp := newFakeIDP(t)
	m := managerFor(idp, "qalum")

	c := idp.defaultClaims("qalum", "n")
	c.HD = "example.com"
	raw := idp.sign(t, c)

	claims, err := m.Verify(context.Background(), "test", "n", raw)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if got, _ := claims.Raw["hd"].(string); got != "example.com" {
		t.Fatalf("raw hd claim = %q, want example.com", got)
	}
}

// --- ID-044: discovery ---

func TestDiscoveryFetchesWellKnownAndCaches(t *testing.T) {
	// ID-044: endpoints come from <issuer>/.well-known/openid-configuration,
	// never hand-configured. The discovered document is cached per provider.
	idp := newFakeIDP(t)
	m := managerFor(idp, "qalum")
	ctx := context.Background()

	p1, err := m.OIDCProvider(ctx, "test")
	if err != nil {
		t.Fatalf("OIDCProvider: %v", err)
	}
	p2, err := m.OIDCProvider(ctx, "test")
	if err != nil {
		t.Fatalf("OIDCProvider (2): %v", err)
	}
	if p1 != p2 {
		t.Fatal("provider not cached; discovery repeated per call")
	}
	if got := atomic.LoadInt64(&idp.discHits); got != 1 {
		t.Fatalf("discovery fetches = %d, want 1", got)
	}
}

func TestDiscoveryUnknownProvider(t *testing.T) {
	idp := newFakeIDP(t)
	m := managerFor(idp, "qalum")
	if _, err := m.OIDCProvider(context.Background(), "absent"); err == nil {
		t.Fatal("OIDCProvider accepted an unknown provider id")
	}
}

func TestDiscoveryFailureIsReported(t *testing.T) {
	// An unreachable issuer must surface as an error, not a silent fallback to
	// an unverified path.
	m := NewManager([]ProviderConfig{{
		ID:       "dead",
		Issuer:   "http://127.0.0.1:1/nowhere",
		ClientID: "qalum",
	}})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := m.OIDCProvider(ctx, "dead"); err == nil {
		t.Fatal("OIDCProvider succeeded against an unreachable issuer")
	}
}

func TestOAuthConfigUsesDiscoveredEndpoints(t *testing.T) {
	idp := newFakeIDP(t)
	m := managerFor(idp, "qalum")

	cfg, err := m.OAuthConfig(context.Background(), "test", "https://control.example.com/callback")
	if err != nil {
		t.Fatalf("OAuthConfig: %v", err)
	}
	if cfg.Endpoint.AuthURL != idp.URL+"/auth" {
		t.Errorf("auth URL = %q, want %q", cfg.Endpoint.AuthURL, idp.URL+"/auth")
	}
	if cfg.Endpoint.TokenURL != idp.URL+"/token" {
		t.Errorf("token URL = %q, want %q", cfg.Endpoint.TokenURL, idp.URL+"/token")
	}
	if cfg.Endpoint.DeviceAuthURL != idp.URL+"/device" {
		t.Errorf("device URL = %q, want %q", cfg.Endpoint.DeviceAuthURL, idp.URL+"/device")
	}
	if cfg.ClientID != "qalum" || cfg.ClientSecret != "test-secret" {
		t.Errorf("client credentials not carried through: %q/%q", cfg.ClientID, cfg.ClientSecret)
	}
	if cfg.RedirectURL != "https://control.example.com/callback" {
		t.Errorf("redirect = %q", cfg.RedirectURL)
	}
	want := []string{"openid", "profile", "email"}
	got := append([]string(nil), cfg.Scopes...)
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("scopes = %v, want %v", cfg.Scopes, want)
	}
}

func TestOAuthConfigUnknownProvider(t *testing.T) {
	idp := newFakeIDP(t)
	m := managerFor(idp, "qalum")
	if _, err := m.OAuthConfig(context.Background(), "absent", "https://x/callback"); err == nil {
		t.Fatal("OAuthConfig accepted an unknown provider id")
	}
}

// A reachable issuer whose discovery document omits the endpoints is equally
// unusable, and equally worth saying out loud.
func TestOAuthConfigRefusesADiscoveryDocumentWithNoEndpoints(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"issuer":"` + srv.URL + `","jwks_uri":"` + srv.URL + `/jwks"}`))
	}))
	t.Cleanup(srv.Close)

	m := NewManager([]ProviderConfig{{ID: "bare", Issuer: srv.URL, ClientID: "qalum"}})
	if _, err := m.OAuthConfig(context.Background(), "bare", "https://x/callback"); err == nil {
		t.Fatal("OAuthConfig accepted a discovery document with no authorization_endpoint")
	}
}

func TestCanRefreshAllowsAfterInterval(t *testing.T) {
	m := NewManager([]ProviderConfig{{ID: "test", Issuer: "https://x", ClientID: "c"}})
	m.minRefresh = 10 * time.Millisecond
	if !m.CanRefresh("test") {
		t.Fatal("first refresh refused")
	}
	time.Sleep(20 * time.Millisecond)
	if !m.CanRefresh("test") {
		t.Fatal("refresh still refused after the interval elapsed")
	}
}

// --- concurrency ---

func TestManagerIsSafeUnderConcurrentUse(t *testing.T) {
	idp := newFakeIDP(t)
	m := managerFor(idp, "qalum")
	raw := idp.sign(t, idp.defaultClaims("qalum", "n"))

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = m.Verify(context.Background(), "test", "n", raw)
			_ = m.List()
			_, _ = m.Get("test")
			_, _ = m.Info("test")
			m.CanRefresh("test")
		}()
	}
	wg.Wait()

	// Discovery is cached under the lock: concurrent first-use must not fan
	// out into one fetch per goroutine.
	if got := atomic.LoadInt64(&idp.discHits); got != 1 {
		t.Fatalf("discovery fetches = %d under concurrency, want 1", got)
	}
}
