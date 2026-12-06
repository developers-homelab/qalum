// Package oidc integrates configured OIDC providers as Relying Party
// (AUTH-022: the server is NOT an Authorization Server). Discovery is from
// <issuer>/.well-known/openid-configuration (ID-044); individual endpoints
// are NEVER configured by hand. JWKS is cached with a bounded, rate-limited
// refresh on unknown kid (ID-045).
package oidc

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/developers-homelab/qalum/internal/server/oidcauth"
	"golang.org/x/oauth2"
)

// ProviderConfig is one configured OIDC provider (Identity design §5.1).
type ProviderConfig struct {
	ID            string
	Issuer        string
	ClientID      string
	ClientSecret  string
	Scopes        []string          // asked for besides openid; empty means profile and email
	Labels        map[string]string // display label for the login page's provider button (AUTH-021)
	AllowedClaims map[string]string // ID-042: every condition must match
	Source        string            // SourceConfig or SourceUI
	// CAPEM replaces the system roots for this provider's TLS, so a private-CA
	// IdP is reached and nothing else is vouched for. InsecureSkipVerify
	// disables verification for this provider only; it exists for a local test
	// IdP.
	CAPEM              string
	InsecureSkipVerify bool
	// GroupsClaim names the ID-token claim that lists the account's groups
	// (default "groups"). AllowedGroups, when set, restricts sign-in to those
	// groups; AdminGroups grants the admin role to their members.
	GroupsClaim   string
	AllowedGroups []string
	AdminGroups   []string
	// Registration is what happens when somebody signs in through this provider
	// and matches no user (AUTH-052): "auto" trusts the provider and lets them
	// straight in, "approval" waits for an administrator, "disabled" refuses.
	// Empty means the deployment-wide identity.registration applies.
	Registration string
}

// certPool parses a PEM bundle, failing on one that holds no certificate.
func certPool(pemData string) (*x509.CertPool, error) {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(pemData)) {
		return nil, errors.New("ca certificate: no PEM certificate found")
	}
	return pool, nil
}

// httpClient is the client used to reach this provider's discovery, token and
// key endpoints, or nil for the default one.
func (c *ProviderConfig) httpClient() *http.Client {
	if !c.InsecureSkipVerify && strings.TrimSpace(c.CAPEM) == "" {
		return nil
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if c.InsecureSkipVerify {
		tlsCfg.InsecureSkipVerify = true //nolint:gosec // an explicit, per-provider, flagged opt-in
	} else if pool, err := certPool(c.CAPEM); err == nil {
		// The bundle was validated on save.
		tlsCfg.RootCAs = pool
	}
	tr.TLSClientConfig = tlsCfg
	return &http.Client{Transport: tr, Timeout: 30 * time.Second}
}

// ClientContext returns ctx carrying the provider's HTTP client, which both
// go-oidc (discovery, JWKS) and oauth2 (token exchange) pick up. A caller that
// reaches the IdP must use it.
func (m *Manager) ClientContext(ctx context.Context, providerID string) context.Context {
	cfg, ok := m.Get(providerID)
	if !ok {
		return ctx
	}
	return clientCtx(ctx, cfg)
}

func clientCtx(ctx context.Context, cfg *ProviderConfig) context.Context {
	if c := cfg.httpClient(); c != nil {
		return oidc.ClientContext(ctx, c)
	}
	return ctx
}

// Manager resolves providers by id and caches OIDC discovery + JWKS.
type Manager struct {
	mu        sync.RWMutex
	providers map[string]*ProviderConfig
	cache     map[string]*oidc.Provider // by provider ID
	// refreshLimiter bounds refresh-on-unknown-kid (ID-045): at most one refresh
	// per provider per minRefresh interval.
	lastRefresh map[string]time.Time
	minRefresh  time.Duration
}

// NewManager builds a manager with the configured providers.
func NewManager(providers []ProviderConfig) *Manager {
	m := &Manager{
		providers:   map[string]*ProviderConfig{},
		cache:       map[string]*oidc.Provider{},
		lastRefresh: map[string]time.Time{},
		minRefresh:  15 * time.Second, // ID-045: unthrottled refresh = DoS path
	}
	for i := range providers {
		m.providers[providers[i].ID] = &providers[i]
	}
	return m
}

// Get returns a provider config by id.
func (m *Manager) Get(id string) (*ProviderConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.providers[id]
	return p, ok
}

// Registration returns the registration setting of an active provider, empty
// when it sets none, and false when no active provider has that id.
func (m *Manager) Registration(id string) (string, bool) {
	p, ok := m.Get(id)
	if !ok {
		return "", false
	}
	return p.Registration, true
}

// List returns the active provider ids (for the login page and the method
// query, CD-004), sorted so the login page does not reorder its buttons
// between requests.
func (m *Manager) List() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]string, 0, len(m.providers))
	for id := range m.providers {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// Replace swaps the active provider set. A provider whose issuer changed or
// that is gone loses its cached discovery document, so the next sign-in
// discovers it afresh; an unchanged one keeps its cache and its refresh clock.
func (m *Manager) Replace(providers []ProviderConfig) {
	next := make(map[string]*ProviderConfig, len(providers))
	for i := range providers {
		p := providers[i]
		next[p.ID] = &p
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for id := range m.cache {
		if cur, ok := next[id]; !ok || cur.Issuer != m.providers[id].Issuer ||
			cur.CAPEM != m.providers[id].CAPEM || cur.InsecureSkipVerify != m.providers[id].InsecureSkipVerify {
			delete(m.cache, id)
		}
	}
	for id := range m.lastRefresh {
		if _, ok := next[id]; !ok {
			delete(m.lastRefresh, id)
		}
	}
	m.providers = next
}

// OIDCProvider returns the discovered oidc.Provider for the configured
// provider, caching it (ID-044).
func (m *Manager) OIDCProvider(ctx context.Context, providerID string) (*oidc.Provider, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p, ok := m.cache[providerID]; ok {
		return p, nil
	}
	cfg, ok := m.providers[providerID]
	if !ok {
		return nil, fmt.Errorf("oidc: unknown provider %q", providerID)
	}
	p, err := oidc.NewProvider(clientCtx(ctx, cfg), cfg.Issuer)
	if err != nil {
		return nil, fmt.Errorf("oidc discovery for %s: %w", providerID, err)
	}
	m.cache[providerID] = p
	return p, nil
}

func contains(list []string, s string) bool {
	for _, e := range list {
		if e == s {
			return true
		}
	}
	return false
}

// CanRefresh reports whether a JWKS refresh for providerID is allowed by the
// rate limiter (ID-045). It records the refresh time when it returns true.
func (m *Manager) CanRefresh(providerID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	last := m.lastRefresh[providerID]
	if time.Since(last) < m.minRefresh {
		return false
	}
	m.lastRefresh[providerID] = time.Now()
	return true
}

// Verifier returns an ID-token verifier for the provider (ID-046). It validates
// iss, aud, exp, and signature. The nonce is bound separately in Verify,
// because go-oidc exposes it as a post-verification claim rather than a
// verifier option. Validation failure is refusal, never a downgrade.
func (m *Manager) Verifier(ctx context.Context, providerID string) (*oidc.IDTokenVerifier, error) {
	p, err := m.OIDCProvider(ctx, providerID)
	if err != nil {
		return nil, err
	}
	cfg, _ := m.Get(providerID)
	return p.Verifier(&oidc.Config{
		ClientID: cfg.ClientID,
	}), nil
}

// ErrNonceMismatch is returned when an ID token's nonce does not match the one
// issued for this authorization (ID-046). Binding the nonce is what ties the
// token to the request that asked for it; without the check a token minted for
// a different authorization would be accepted.
var ErrNonceMismatch = errors.New("oidc: id token nonce does not match the authorization request")

// Info returns the public provider info the login page shows
// (oidcauth.ProviderLister, AUTH-021).
func (m *Manager) Info(id string) (oidcauth.ProviderInfo, bool) {
	cfg, ok := m.Get(id)
	if !ok {
		return oidcauth.ProviderInfo{}, false
	}
	label := id
	if cfg.Labels != nil {
		if l, ok := cfg.Labels["display"]; ok && l != "" {
			label = l
		}
	}
	return oidcauth.ProviderInfo{ID: cfg.ID, Label: label, Issuer: cfg.Issuer}, true
}

// List returns the configured provider IDs (oidcauth.ProviderLister — CD-004).
// Re-declared here to satisfy the oidcauth.ProviderLister interface signature;
// the method above has the same receiver and is the canonical implementation.
func (m *Manager) InfoAdapter() []oidcauth.ProviderInfo {
	return nil
}

// OAuthConfig returns the oauth2.Config for the provider's authorization code
// flow (oidcauth.OAuthConfigGetter). Scopes default to openid+profile+email; a
// provider that lists its own gets openid plus those.
func (m *Manager) OAuthConfig(ctx context.Context, providerID, redirectURL string) (*oauth2.Config, error) {
	cfg, ok := m.Get(providerID)
	if !ok {
		return nil, fmt.Errorf("oidc: unknown provider %q", providerID)
	}
	endpoint, err := pOAuth2Endpoint(ctx, m, providerID)
	if err != nil {
		return nil, err
	}
	scopes := []string{oidc.ScopeOpenID, "profile", "email"}
	if len(cfg.Scopes) > 0 {
		// The list is the user's, verbatim: providers name scopes differently.
		// openid is the one an OIDC sign-in cannot do without.
		scopes = append([]string(nil), cfg.Scopes...)
		if !contains(scopes, oidc.ScopeOpenID) {
			scopes = append([]string{oidc.ScopeOpenID}, scopes...)
		}
	}
	return &oauth2.Config{
		ClientID:     cfg.ClientID,
		ClientSecret: cfg.ClientSecret,
		RedirectURL:  redirectURL,
		Endpoint:     endpoint,
		Scopes:       scopes,
	}, nil
}

// Verify validates an OIDC ID token and returns the verified claims
// (oidcauth.IDTokenVerifier — ID-046). Nonce is checked; signature is
// verified against the provider's JWKS.
func (m *Manager) Verify(ctx context.Context, providerID, nonce, rawIDToken string) (*oidcauth.Claims, error) {
	verifier, err := m.Verifier(ctx, providerID)
	if err != nil {
		return nil, err
	}
	tok, err := verifier.Verify(ctx, rawIDToken)
	if err != nil {
		return nil, fmt.Errorf("oidc verify token: %w", err)
	}
	// ID-046: the nonce is part of validation, not an optional extra. Compare
	// in constant time so the check does not leak the expected value.
	if subtle.ConstantTimeCompare([]byte(tok.Nonce), []byte(nonce)) != 1 {
		return nil, ErrNonceMismatch
	}
	claims := &oidcauth.Claims{
		Issuer:  tok.Issuer,
		Subject: tok.Subject,
		Raw:     map[string]interface{}{},
	}
	// Claims unmarshals into the destination, so it needs the map's address.
	// Passing the map by value fails, and the failure is what ID-042's claim
	// conditions would then be evaluated against — an empty set.
	if err := tok.Claims(&claims.Raw); err != nil {
		return nil, fmt.Errorf("oidc: decode id token claims: %w", err)
	}
	if v, ok := claims.Raw["email"].(string); ok {
		claims.Email = v
	}
	if v, ok := claims.Raw["email_verified"].(bool); ok {
		claims.EmailVerified = v
	}
	if v, ok := claims.Raw["name"].(string); ok {
		claims.Name = v
	}
	return claims, nil
}

// pOAuth2Endpoint fetches the OAuth2 endpoint from the discovered provider.
func pOAuth2Endpoint(ctx context.Context, m *Manager, providerID string) (oauth2.Endpoint, error) {
	p, err := m.OIDCProvider(ctx, providerID)
	if err != nil {
		// Returned rather than swallowed. A zero Endpoint makes
		// oauth2.AuthCodeURL produce a *relative* URL, so the caller redirects
		// the browser to a path on its own host and the user gets an
		// unexplained 404 -- with the real cause (an unreachable issuer, or one
		// whose discovery document names a different issuer) nowhere in sight.
		return oauth2.Endpoint{}, fmt.Errorf("oidc: discover provider %q: %w", providerID, err)
	}
	var cfg struct {
		AuthURL     string `json:"authorization_endpoint"`
		TokenURL    string `json:"token_endpoint"`
		DeviceURL   string `json:"device_authorization_endpoint"`
		UserInfoURL string `json:"userinfo_endpoint"`
	}
	if err := p.Claims(&cfg); err != nil {
		return oauth2.Endpoint{}, fmt.Errorf("oidc: read discovery document for %q: %w", providerID, err)
	}
	// A discovery document without these is not usable, and saying so here is
	// the difference between a named misconfiguration and a mystery redirect.
	if cfg.AuthURL == "" || cfg.TokenURL == "" {
		return oauth2.Endpoint{}, fmt.Errorf(
			"oidc: provider %q discovery document has no authorization_endpoint or token_endpoint", providerID)
	}
	return oauth2.Endpoint{
		AuthURL:       cfg.AuthURL,
		TokenURL:      cfg.TokenURL,
		DeviceAuthURL: cfg.DeviceURL,
		AuthStyle:     oauth2.AuthStyleAutoDetect,
	}, nil
}
