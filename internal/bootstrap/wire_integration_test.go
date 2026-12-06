//go:build integration

package bootstrap

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/identity/oidc"
	"github.com/developers-homelab/qalum/internal/server"
	"github.com/developers-homelab/qalum/internal/server/devicekey"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

func wireFor(t *testing.T, cfg *config.Config) (*Deps, *server.Server) {
	t.Helper()
	srv, err := server.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	d, err := Wire(context.Background(), cfg, srv, "test")
	if err != nil {
		t.Fatalf("Wire: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d, srv
}

func TestWireConstructsTheCoreServices(t *testing.T) {
	d, _ := wireFor(t, testConfig(t))

	if d.DB == nil {
		t.Error("no database opened")
	}
	if d.TunnelAuth == nil {
		t.Error("no tunnel credential service (AUTH-001)")
	}
	if d.ChannelMap == nil {
		t.Error("no channel map (ID-034 revocation needs one)")
	}
	if d.Tunnels == nil {
		t.Error("no tunnel registry")
	}
	if d.Channels == nil {
		t.Error("no channel mux")
	}
	if d.Prefixes == nil {
		t.Error("no prefix allocator")
	}
	if d.Audit == nil {
		t.Error("no audit service (AUD-005 requires one)")
	}
}

func TestWireWithoutProvidersStartsWithNoActiveProvider(t *testing.T) {
	// ID-020: a fresh deployment is usable without an external IdP. The OIDC
	// plumbing is still built, because an administrator can add a provider in
	// the console while the server runs; it just has nothing active.
	cfg := testConfig(t)
	cfg.Identity.Providers = nil
	d, _ := wireFor(t, cfg)

	if d.OIDCManager == nil || d.OIDCProviders == nil || d.OIDCAuth == nil {
		t.Fatal("OIDC plumbing must exist so a console-created provider can work without a restart")
	}
	if got := d.OIDCManager.List(); len(got) != 0 {
		t.Errorf("active providers = %v, want none", got)
	}
}

func TestWireLoadsConsoleProvidersAlongsideConfiguredOnes(t *testing.T) {
	cfg := testConfig(t)
	cfg.Identity.Providers = []config.OIDCProviderConfig{{
		ID: "corp", Issuer: "https://idp.example.com", ClientID: "c", RedirectURL: "https://x/cb",
	}}
	d, _ := wireFor(t, cfg)

	if _, err := d.OIDCProviders.Create(context.Background(), oidc.Input{
		ID: "team", Issuer: "https://team.example.com", ClientID: "t", ClientSecret: "s", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if got := d.OIDCManager.List(); len(got) != 2 {
		t.Fatalf("active = %v, want corp and team without a restart", got)
	}
	if _, err := d.OIDCProviders.Update(context.Background(), oidc.Input{ID: "corp", ClientID: "x"}); !errors.Is(err, oidc.ErrReadOnly) {
		t.Fatalf("editing a configured provider: err = %v, want ErrReadOnly", err)
	}
}

func TestWireWithProvidersBuildsTheOIDCPath(t *testing.T) {
	cfg := testConfig(t)
	cfg.Identity.Providers = []config.OIDCProviderConfig{{
		ID: "keycloak", Issuer: "https://kc.example.com/realms/main",
		ClientID: "qalum", RedirectURL: "https://control.example.com/v1/console/auth/oidc/callback",
	}}
	cfg.Identity.AutoProvision = true
	d, _ := wireFor(t, cfg)

	if d.OIDCManager == nil {
		t.Fatal("no OIDC manager")
	}
	if d.Provisioning == nil {
		t.Fatal("no provisioning service")
	}
	if d.OIDCAuth == nil {
		t.Fatal("no OIDC auth")
	}
	if got := d.OIDCManager.List(); len(got) != 1 || got[0] != "keycloak" {
		t.Fatalf("providers = %v, want [keycloak]", got)
	}
}

func TestWireCarriesProviderConfigThrough(t *testing.T) {
	cfg := testConfig(t)
	cfg.Identity.Providers = []config.OIDCProviderConfig{{
		ID: "google", Issuer: "https://accounts.google.com",
		ClientID: "client-abc", ClientSecret: "secret-xyz",
		RedirectURL: "https://control.example.com/v1/console/auth/oidc/callback",
		Labels:      map[string]string{"display": "Google Workspace"},
	}}
	d, _ := wireFor(t, cfg)

	p, ok := d.OIDCManager.Get("google")
	if !ok {
		t.Fatal("provider not registered")
	}
	if p.Issuer != "https://accounts.google.com" || p.ClientID != "client-abc" || p.ClientSecret != "secret-xyz" {
		t.Fatalf("provider config not carried through: %+v", p)
	}
	info, _ := d.OIDCManager.Info("google")
	if info.Label != "Google Workspace" {
		t.Fatalf("label = %q, want Google Workspace", info.Label)
	}
}

func TestWireCarriesAdminClaimOnlyAsAPair(t *testing.T) {
	// ID-043: adminClaim is a [key, value] pair; anything else must not
	// half-configure auto-promotion.
	for name, claim := range map[string][]string{
		"pair":    {"qalum_admin", "true"},
		"partial": {"qalum_admin"},
		"empty":   nil,
	} {
		t.Run(name, func(t *testing.T) {
			cfg := testConfig(t)
			cfg.Identity.Providers = []config.OIDCProviderConfig{{
				ID: "google", Issuer: "https://accounts.google.com",
				ClientID: "c", RedirectURL: "https://control.example.com/cb",
			}}
			cfg.Identity.AdminClaim = claim
			d, _ := wireFor(t, cfg)

			want := [2]string{}
			if len(claim) == 2 {
				want = [2]string{claim[0], claim[1]}
			}
			if d.OIDCAuth.AdminClaim != want {
				t.Fatalf("AdminClaim = %v, want %v", d.OIDCAuth.AdminClaim, want)
			}
		})
	}
}

// --- defaults the spec fixes ---

func TestRandomFallbackIsOffByDefault(t *testing.T) {
	// HM-011: random fallback is configurable and disabled by default. A
	// requested prefix that is taken must be refused, not substituted.
	d, _ := wireFor(t, testConfig(t))

	if _, err := d.Prefixes.Allocate("cred-a", "p1", "demo", 0, false); err != nil {
		t.Fatalf("first allocation: %v", err)
	}
	// A second credential asks for the same prefix and accepts a substitute.
	res, err := d.Prefixes.Allocate("cred-b", "p2", "demo", 0, true)
	if err == nil {
		t.Fatalf("allocation succeeded as %q; random fallback is on by default", res.Allocated)
	}
}

func TestGracePeriodDefaultsToSixtySeconds(t *testing.T) {
	// HM-015: the Server MUST retain ephemeral prefixes for a configurable
	// grace period, default 60 seconds.
	d, _ := wireFor(t, testConfig(t))

	if _, err := d.Prefixes.Allocate("cred-a", "p1", "demo", 0, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	d.Prefixes.Release("demo", "cred-a")

	// Still held part-way through the window.
	d.Prefixes.Cleanup(time.Now().Add(59 * time.Second))
	if ok := d.Prefixes.Reclaim("demo", "cred-a"); !ok {
		t.Fatal("prefix released before the 60s grace period elapsed")
	}
}

// --- credential authentication at upgrade (WS-002, AUTH-001) ---

func TestChannelAuthenticatorRequiresOneOfTheTwoCredentials(t *testing.T) {
	// AUTH-001: a device key or an API key opens a channel. A request that
	// presents neither is refused before anything is looked up.
	d, _ := wireFor(t, testConfig(t))
	a := &devicekey.ChannelAuthenticator{Tunnel: d.TunnelAuth}

	for name, tc := range map[string]struct {
		header string
		want   error
	}{
		"absent":                         {"", identity.ErrNoCredential},
		"short":                          {"Bear", identity.ErrNoCredential},
		"wrong scheme":                   {"Basic dXNlcjpwYXNz", identity.ErrNoCredential},
		"no scheme":                      {"pth_abc_secret", identity.ErrNoCredential},
		"bearer of nothing recognisable": {"Bearer not-a-credential", identity.ErrInvalidToken},
	} {
		req := httptest.NewRequest(http.MethodGet, "/connect", nil)
		if tc.header != "" {
			req.Header.Set("Authorization", tc.header)
		}
		if _, err := a.AuthenticateControlChannel(context.Background(), req); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.want)
		}
	}
}

func TestChannelAuthenticatorRejectsAnUnknownAPIKey(t *testing.T) {
	d, _ := wireFor(t, testConfig(t))
	a := &devicekey.ChannelAuthenticator{Tunnel: d.TunnelAuth}

	req := httptest.NewRequest(http.MethodGet, "/connect", nil)
	req.Header.Set("Authorization", "Bearer "+identity.APIKeyPrefix+strings.Repeat("a", 43))
	if _, err := a.AuthenticateControlChannel(context.Background(), req); err == nil {
		t.Fatal("an unknown API key authenticated the control channel")
	}
}

func TestAPthTokenOfTheReplacedModelIsRefused(t *testing.T) {
	// AUTH-001: the server used to verify `pth_` tokens against the credential
	// table of the model it replaces, so a token issued before 2026-09-06 --
	// or by the password exchange that outlived it -- still opened channels.
	d, _ := wireFor(t, testConfig(t))
	a := &devicekey.ChannelAuthenticator{Tunnel: d.TunnelAuth}

	req := httptest.NewRequest(http.MethodGet, "/connect", nil)
	req.Header.Set("Authorization", "Bearer pth_deadbeef0123_"+strings.Repeat("a", 64))
	if _, err := a.AuthenticateControlChannel(context.Background(), req); !errors.Is(err, identity.ErrInvalidToken) {
		t.Fatalf("a pth_ token = %v, want ErrInvalidToken", err)
	}
}

func TestADeviceKeyOpensAChannelAndARevokedOneDoesNot(t *testing.T) {
	// AUTH-030 through the real wiring: register, take a challenge, sign it,
	// present it. Then AUTH-032: revoke, and the same key gets nothing.
	d, _ := wireFor(t, testConfig(t))
	ctx := context.Background()
	a := &devicekey.ChannelAuthenticator{Tunnel: d.TunnelAuth}

	p := &identity.Principal{
		ID: "p-devicekey", Issuer: "local", Subject: "devicekey-user",
		Status: identity.StatusActive,
	}
	if err := d.Principals.CreatePrincipal(ctx, p); err != nil {
		t.Fatalf("CreatePrincipal: %v", err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	key, err := d.DeviceLogin.RegisterDirect(ctx, p.ID, pub, "test-box", "")
	if err != nil {
		t.Fatalf("RegisterDirect: %v", err)
	}

	sign := func() *http.Request {
		nonce, _, err := d.TunnelAuth.IssueChallenge(ctx, key.ID)
		if err != nil {
			t.Fatalf("IssueChallenge: %v", err)
		}
		req := httptest.NewRequest(http.MethodGet, "/connect", nil)
		req.Header.Set(protocol.HeaderDeviceKeyID, key.ID)
		req.Header.Set(protocol.HeaderChallenge, devicekey.EncodeHeader(nonce))
		req.Header.Set(protocol.HeaderSignature,
			devicekey.EncodeHeader(identity.SignChallenge(d.TunnelAuth.Audience, key.ID, priv, nonce)))
		return req
	}

	cred, err := a.AuthenticateControlChannel(ctx, sign())
	if err != nil {
		t.Fatalf("a valid device key was refused: %v", err)
	}
	if cred.PrincipalID != p.ID || cred.Kind != identity.KindDeviceKey {
		t.Errorf("credential = %+v, want the device key of %s", cred, p.ID)
	}

	// The nonce is spent on use, so a captured upgrade request cannot be
	// replayed into a second channel.
	replay := sign()
	if _, err := a.AuthenticateControlChannel(ctx, replay); err != nil {
		t.Fatalf("a second fresh challenge was refused: %v", err)
	}
	if _, err := a.AuthenticateControlChannel(ctx, replay); !errors.Is(err, identity.ErrUnknownChallenge) {
		t.Errorf("a replayed challenge = %v, want ErrUnknownChallenge", err)
	}

	if err := d.TunnelAuth.RevokeDeviceKey(ctx, key.ID, "test"); err != nil {
		t.Fatalf("RevokeDeviceKey: %v", err)
	}
	if _, _, err := d.TunnelAuth.IssueChallenge(ctx, key.ID); !errors.Is(err, identity.ErrRevoked) {
		t.Errorf("a revoked key was issued a challenge: %v", err)
	}
}

func TestAnAPIKeyOpensAChannelAndARevokedOneDoesNot(t *testing.T) {
	d, _ := wireFor(t, testConfig(t))
	ctx := context.Background()
	a := &devicekey.ChannelAuthenticator{Tunnel: d.TunnelAuth}

	p := &identity.Principal{
		ID: "p-apikey", Issuer: "local", Subject: "apikey-user",
		Status: identity.StatusActive,
	}
	if err := d.Principals.CreatePrincipal(ctx, p); err != nil {
		t.Fatalf("CreatePrincipal: %v", err)
	}
	secret, hash, err := identity.NewAPIKeySecret()
	if err != nil {
		t.Fatalf("NewAPIKeySecret: %v", err)
	}
	if err := d.Keys.CreateAPIKey(ctx,
		&identity.APIKey{ID: "ak-1", PrincipalID: p.ID, Label: "ci"}, hash); err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/connect", nil)
	req.Header.Set("Authorization", "Bearer "+secret)
	cred, err := a.AuthenticateControlChannel(ctx, req)
	if err != nil {
		t.Fatalf("a valid API key was refused: %v", err)
	}
	if cred.Kind != identity.KindAPIKey || cred.PrincipalID != p.ID {
		t.Errorf("credential = %+v, want the API key of %s", cred, p.ID)
	}

	if err := d.TunnelAuth.RevokeAPIKey(ctx, "ak-1", "rotated"); err != nil {
		t.Fatalf("RevokeAPIKey: %v", err)
	}
	if _, err := a.AuthenticateControlChannel(ctx, req); !errors.Is(err, identity.ErrRevoked) {
		t.Errorf("a revoked API key still opened a channel: %v", err)
	}
}

func TestASuspendedPrincipalCannotOpenAChannelWithEitherCredential(t *testing.T) {
	// AUTH-061: suspension takes access away, whichever credential is held.
	d, _ := wireFor(t, testConfig(t))
	ctx := context.Background()
	a := &devicekey.ChannelAuthenticator{Tunnel: d.TunnelAuth}

	p := &identity.Principal{
		ID: "p-suspended", Issuer: "local", Subject: "suspended-user",
		Status: identity.StatusActive,
	}
	if err := d.Principals.CreatePrincipal(ctx, p); err != nil {
		t.Fatalf("CreatePrincipal: %v", err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	key, err := d.DeviceLogin.RegisterDirect(ctx, p.ID, pub, "box", "")
	if err != nil {
		t.Fatalf("RegisterDirect: %v", err)
	}
	secret, hash, err := identity.NewAPIKeySecret()
	if err != nil {
		t.Fatalf("NewAPIKeySecret: %v", err)
	}
	if err := d.Keys.CreateAPIKey(ctx,
		&identity.APIKey{ID: "ak-s", PrincipalID: p.ID}, hash); err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}

	nonce, _, challengeErr := d.TunnelAuth.IssueChallenge(ctx, key.ID)
	if challengeErr != nil {
		t.Fatalf("IssueChallenge: %v", challengeErr)
	}
	if err := d.Principals.SetPrincipalStatus(ctx, p.ID, identity.StatusSuspended); err != nil {
		t.Fatalf("SetPrincipalStatus: %v", err)
	}

	dk := httptest.NewRequest(http.MethodGet, "/connect", nil)
	dk.Header.Set(protocol.HeaderDeviceKeyID, key.ID)
	dk.Header.Set(protocol.HeaderChallenge, devicekey.EncodeHeader(nonce))
	dk.Header.Set(protocol.HeaderSignature,
		devicekey.EncodeHeader(identity.SignChallenge(d.TunnelAuth.Audience, key.ID, priv, nonce)))
	if _, err := a.AuthenticateControlChannel(ctx, dk); !errors.Is(err, identity.ErrSuspended) {
		t.Errorf("device key of a suspended user = %v, want ErrSuspended", err)
	}

	ak := httptest.NewRequest(http.MethodGet, "/connect", nil)
	ak.Header.Set("Authorization", "Bearer "+secret)
	if _, err := a.AuthenticateControlChannel(ctx, ak); !errors.Is(err, identity.ErrSuspended) {
		t.Errorf("API key of a suspended user = %v, want ErrSuspended", err)
	}
}

func TestCloseReleasesTheDatabase(t *testing.T) {
	d, _ := wireFor(t, testConfig(t))
	if err := d.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// A second close must not panic; Cleanup will call it again.
	_ = d.Close()
}
