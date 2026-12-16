//go:build integration

package access_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	modid "github.com/pangolin-framework/pangolin/modules/identity"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/server/foundation"
	"github.com/developers-homelab/qalum/internal/server/modules/access"
	"github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

func openAccessTestEnv(t *testing.T, mutCfg func(*config.Config)) (*foundation.Stack, contracts.AccessService, contracts.TunnelCredentialVerifier, contracts.SettingsService) {
	t.Helper()
	cfg := &config.Config{
		Server:  config.ServerConfig{DataDir: t.TempDir()},
		Control: config.ControlConfig{Host: "localhost"},
		Domains: []config.DomainConfig{{ID: "d0", Host: "tunnel.example.test", Default: true}},
		Seed: config.SeedConfig{
			Username: "admin",
			Password: "AdminPassword123!",
			Name:     "Root Admin",
		},
	}
	if mutCfg != nil {
		mutCfg(cfg)
	}
	fastPW := modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8}
	stack, err := foundation.Open(context.Background(), foundation.Options{
		Config:                          cfg,
		ExtraMigrations:                 []foundation.MigrationSource{access.MigrationSource(dbport.EngineSQLite)},
		PasswordParams:                  &fastPW,
		AllowLoopbackOIDC:               true,
		AllowInsecureLoopbackOIDCForDev: true,
	})
	if err != nil {
		t.Fatalf("foundation.Open: %v", err)
	}
	t.Cleanup(func() { _ = stack.Close() })

	svc, verifier, settingsSvc, err := access.WireDirect(stack)
	if err != nil {
		t.Fatalf("access.WireDirect: %v", err)
	}
	return stack, svc, verifier, settingsSvc
}

func TestEffectivePermissionsFollowParentGrantPrecedence(t *testing.T) {
	ctx := t.Context()
	stack, svc, _, _ := openAccessTestEnv(t, nil)
	seed, err := svc.ApplySeed(ctx)
	if err != nil {
		t.Fatal(err)
	}
	member, err := svc.CreateAccount(ctx, seed.PrincipalID, contracts.CreateAccountRequest{
		Username: "member", Password: "MemberPassword123!",
	})
	if err != nil {
		t.Fatal(err)
	}
	userCtx, err := stack.BindUser(ctx, member.ID)
	if err != nil {
		t.Fatal(err)
	}
	adminCtx, err := stack.BindUser(ctx, seed.PrincipalID)
	if err != nil {
		t.Fatal(err)
	}
	parent := policy.Grant{
		Scope: foundation.HostScopeRef, Permission: foundation.PermAPIKeysRead,
		Provider: policy.ProviderRole, ProviderKey: foundation.RoleUser, Decision: policy.Deny,
	}
	const child = foundation.PermAPIKeysCreate
	for _, want := range []bool{false, true} {
		if want {
			// The direct user grant overrides the role denial on the parent.
			parent.Provider = policy.ProviderUser
			parent.ProviderKey = policy.PrincipalKey(scope.PrincipalRef{Kind: "user", ID: member.ID})
			parent.Decision = policy.Allow
		}
		if err := stack.PolicyStore.SetGrant(ctx, parent); err != nil {
			t.Fatal(err)
		}
		err := stack.Authorizer.Authorize(userCtx, child)
		if (err == nil) != want || (err != nil && !errors.Is(err, scope.ErrDenied)) {
			t.Fatalf("authorize %s, want allowed=%v, got %v", child, want, err)
		}
		perms, err := svc.EffectivePermissions(ctx, member.ID)
		if err != nil || perms[child] != want {
			t.Errorf("effective %s = %v, want %v (%v)", child, perms[child], want, err)
		}
		view, err := svc.EffectivePermissions(adminCtx, member.ID)
		if err != nil || view[child] != want || view[foundation.PermAuditRead] {
			t.Errorf("admin view of member permissions = %v, want %s=%v and no audit access (%v)", view, child, want, err)
		}
		// Account mapping runs in a system transaction with a different principal.
		account, err := svc.GetAccount(ctx, member.ID)
		if err != nil || slices.Contains(account.Permissions, child) != want {
			t.Errorf("account permissions = %v, want %s=%v (%v)", account.Permissions, child, want, err)
		}
	}
}

func TestAccessSeedLoginSuspendLastAdminAndRoles(t *testing.T) {
	ctx := context.Background()
	stack, svc, _, _ := openAccessTestEnv(t, nil)

	var suspendedEvents []string
	foundation.Subscribe(stack.Events, func(_ context.Context, ev contracts.PrincipalSuspendedEvent) {
		suspendedEvents = append(suspendedEvents, ev.PrincipalID)
	})

	seedRes, err := svc.ApplySeed(ctx)
	if err != nil || !seedRes.Applied || seedRes.PrincipalID == "" {
		t.Fatalf("ApplySeed = (%+v, %v)", seedRes, err)
	}
	adminID := seedRes.PrincipalID

	// Second ApplySeed is a no-op because an active admin exists.
	seedRes2, err := svc.ApplySeed(ctx)
	if err != nil || seedRes2.Applied {
		t.Fatalf("second ApplySeed = (%+v, %v), want Applied=false", seedRes2, err)
	}

	// Password login + verify session/access token + refresh + replay detection.
	tokens, err := svc.LoginPassword(ctx, "admin", "AdminPassword123!", "127.0.0.1", "test-ua")
	if err != nil || tokens.AccessToken == "" || tokens.RefreshToken == "" {
		t.Fatalf("LoginPassword = (%+v, %v)", tokens, err)
	}
	if acc, _, err := svc.VerifyAccessToken(ctx, tokens.AccessToken); err != nil || acc.ID != adminID {
		t.Fatalf("VerifyAccessToken = (%+v, %v)", acc, err)
	}
	refreshed, err := svc.RefreshSession(ctx, tokens.RefreshToken, "127.0.0.1", "test-ua")
	if err != nil || refreshed.RefreshToken == tokens.RefreshToken {
		t.Fatalf("RefreshSession = (%+v, %v)", refreshed, err)
	}
	// Replay of already-used refresh token must fail and revoke family.
	if _, err := svc.RefreshSession(ctx, tokens.RefreshToken, "127.0.0.1", "test-ua"); !errors.Is(err, contracts.ErrUnauthorized) {
		t.Fatalf("replayed RefreshSession err = %v, want ErrUnauthorized", err)
	}

	// CN-024: Cannot suspend or delete the sole active administrator.
	if _, err := svc.SuspendAccount(ctx, adminID, adminID, "self"); !errors.Is(err, contracts.ErrLastAdmin) {
		t.Fatalf("SuspendAccount(last admin) = %v, want ErrLastAdmin", err)
	}
	if err := svc.DeleteAccount(ctx, adminID, adminID); !errors.Is(err, contracts.ErrLastAdmin) {
		t.Fatalf("DeleteAccount(last admin) = %v, want ErrLastAdmin", err)
	}

	// Create regular user, suspend them -> LoginPassword must return ErrUnauthorized (401, CN-019).
	bob, err := svc.CreateAccount(ctx, adminID, contracts.CreateAccountRequest{
		Username: "bob",
		Password: "BobPassword123!",
	})
	if err != nil {
		t.Fatalf("CreateAccount(bob): %v", err)
	}
	if _, err := svc.SuspendAccount(ctx, adminID, bob.ID, "violation"); err != nil {
		t.Fatalf("SuspendAccount(bob): %v", err)
	}
	if len(suspendedEvents) != 1 || suspendedEvents[0] != bob.ID {
		t.Fatalf("suspendedEvents = %v, want [%s]", suspendedEvents, bob.ID)
	}
	if _, err := svc.LoginPassword(ctx, "bob", "BobPassword123!", "127.0.0.1", "test-ua"); !errors.Is(err, contracts.ErrUnauthorized) {
		t.Fatalf("suspended login err = %v, want ErrUnauthorized (CN-019)", err)
	}

	// Custom role CRUD + holder count + cascade delete.
	role, err := svc.CreateRole(ctx, adminID, "operator", "Ops team")
	if err != nil {
		t.Fatalf("CreateRole: %v", err)
	}
	if err := svc.GrantRole(ctx, adminID, bob.ID, role.Name); err != nil {
		t.Fatalf("GrantRole: %v", err)
	}
	roles, err := svc.ListRoles(ctx)
	if err != nil || len(roles) != 3 {
		t.Fatalf("ListRoles = (%d, %v), want 3", len(roles), err)
	}
	if err := svc.DeleteRole(ctx, adminID, role.Name); err != nil {
		t.Fatalf("DeleteRole(cascade): %v", err)
	}
	if err := svc.DeleteRole(ctx, adminID, foundation.RoleAdmin); !errors.Is(err, contracts.ErrBuiltinRole) {
		t.Fatalf("DeleteRole(builtin) = %v, want ErrBuiltinRole", err)
	}
}

func TestAccessDeviceKeysAPIKeysAndTunnelVerifier(t *testing.T) {
	ctx := context.Background()
	_, svc, verifier, settingsSvc := openAccessTestEnv(t, nil)

	seedRes, err := svc.ApplySeed(ctx)
	if err != nil {
		t.Fatalf("ApplySeed: %v", err)
	}
	adminID := seedRes.PrincipalID

	// Enable per-user device login confirmation code (AUTH-026).
	if _, err := settingsSvc.Set(ctx, adminID, "user", adminID, "identity.deviceLoginConfirmation", "true"); err != nil {
		t.Fatalf("enable confirmation setting: %v", err)
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	enr, err := svc.StartDeviceEnrollment(ctx, contracts.StartDeviceEnrollmentRequest{
		PublicKey: pub,
		Hostname:  "workstation",
	})
	if err != nil || enr.Status != "pending" {
		t.Fatalf("StartDeviceEnrollment = (%+v, %v)", enr, err)
	}
	appr, err := svc.ApproveDeviceEnrollment(ctx, adminID, enr.Handle, "my-laptop")
	if err != nil || appr.Status != "awaiting_confirmation" || appr.ConfirmCode == "" {
		t.Fatalf("ApproveDeviceEnrollment = (%+v, %v)", appr, err)
	}
	// Wrong code returns InvalidConfirmCodeError with attempts left.
	if _, err := svc.ConfirmDeviceEnrollment(ctx, enr.Handle, "WRONG-CODE"); !errors.Is(err, contracts.ErrInvalidConfirmCode) {
		t.Fatalf("wrong confirm code err = %v, want ErrInvalidConfirmCode", err)
	}
	confirmed, err := svc.ConfirmDeviceEnrollment(ctx, enr.Handle, appr.ConfirmCode)
	if err != nil || confirmed.Status != "approved" || confirmed.KeyID == "" {
		t.Fatalf("ConfirmDeviceEnrollment = (%+v, %v)", confirmed, err)
	}

	// Challenge-response verify + replay detection (409) + revoked (403).
	ch, err := svc.IssueDeviceChallenge(ctx, confirmed.KeyID)
	if err != nil {
		t.Fatalf("IssueDeviceChallenge: %v", err)
	}
	rawNonce, _ := base64.RawURLEncoding.DecodeString(ch.Challenge)
	sig := ed25519.Sign(priv, protocol.ChallengeMessage("localhost", confirmed.KeyID, rawNonce))
	signedReq := contracts.SignedRequest{
		KeyID:     confirmed.KeyID,
		Challenge: base64.URLEncoding.EncodeToString(rawNonce), // padded base64 tolerance
		Signature: base64.URLEncoding.EncodeToString(sig),
	}
	tp, err := verifier.VerifyDeviceKeyChallenge(ctx, signedReq)
	if err != nil || tp.PrincipalID != adminID || tp.CredentialID != confirmed.KeyID {
		t.Fatalf("VerifyDeviceKeyChallenge = (%+v, %v)", tp, err)
	}
	if _, err := verifier.VerifyDeviceKeyChallenge(ctx, signedReq); !errors.Is(err, contracts.ErrChallengeReplay) {
		t.Fatalf("replayed challenge err = %v, want ErrChallengeReplay", err)
	}

	// Signed HTTP request verify.
	ch2, err := svc.IssueDeviceChallenge(ctx, confirmed.KeyID)
	if err != nil {
		t.Fatalf("IssueDeviceChallenge(2): %v", err)
	}
	rawNonce2, _ := base64.RawURLEncoding.DecodeString(ch2.Challenge)
	body := []byte(`{"ok":true}`)
	req2, _ := http.NewRequest(http.MethodPost, "http://localhost/v1/console/me", nil)
	protocol.SignRequest(req2, body, confirmed.KeyID, priv, rawNonce2)
	_, acc2, err := verifier.VerifyDeviceKeyHTTPRequest(ctx, contracts.SignedRequest{
		KeyID:      req2.Header.Get(protocol.HeaderDeviceKeyID),
		Challenge:  req2.Header.Get(protocol.HeaderChallenge),
		Signature:  req2.Header.Get(protocol.HeaderSignature),
		Method:     http.MethodPost,
		RequestURI: "/v1/console/me",
		Body:       body,
	})
	if err != nil || acc2.ID != adminID {
		t.Fatalf("VerifyDeviceKeyHTTPRequest = (%+v, %v)", acc2, err)
	}

	// API key: pthk_ prefix, verify active, revoke -> ErrCredentialRevoked (403).
	issued, err := svc.CreateAPIKey(ctx, adminID, "ci-key", nil)
	if err != nil || !strings.HasPrefix(issued.Secret, "pthk_") {
		t.Fatalf("CreateAPIKey = (%+v, %v)", issued, err)
	}
	apiTP, err := verifier.VerifyAPIKey(ctx, issued.Secret)
	if err != nil || apiTP.PrincipalID != adminID {
		t.Fatalf("VerifyAPIKey = (%+v, %v)", apiTP, err)
	}
	if _, err := svc.RevokeAPIKey(ctx, adminID, adminID, issued.Key.ID, "rotated"); err != nil {
		t.Fatalf("RevokeAPIKey: %v", err)
	}
	if _, err := verifier.VerifyAPIKey(ctx, issued.Secret); !errors.Is(err, contracts.ErrCredentialRevoked) {
		t.Fatalf("revoked VerifyAPIKey err = %v, want ErrCredentialRevoked", err)
	}
}

func TestAccessSettingsOIDCDualSourceAndAuditArchive(t *testing.T) {
	ctx := context.Background()
	localOff := false
	_, svc, _, settingsSvc := openAccessTestEnv(t, func(cfg *config.Config) {
		cfg.Identity.LocalAccounts = &localOff
		cfg.Audit.Archive.Dir = t.TempDir()
		cfg.Identity.Providers = []config.OIDCProviderConfig{{
			ID:           "cfg-idp",
			Issuer:       "https://idp.internal.test",
			ClientID:     "cid",
			ClientSecret: "csec",
		}}
	})

	admin, err := svc.SeedAdminOffline(ctx, "offlineadmin", "OfflinePass123!", "Offline Admin")
	if err != nil {
		t.Fatalf("SeedAdminOffline: %v", err)
	}

	// Config provider is read-only; UI provider can be added, updated, deleted.
	if err := svc.DeleteOIDCProvider(ctx, admin.ID, "cfg-idp"); !errors.Is(err, contracts.ErrOIDCReadOnly) {
		t.Fatalf("DeleteOIDCProvider(config) = %v, want ErrOIDCReadOnly", err)
	}
	uiProv, err := svc.CreateOIDCProvider(ctx, admin.ID, contracts.OIDCProviderInput{
		ID:           "ui-idp",
		DisplayName:  "UI IdP",
		Issuer:       "https://10.0.0.5/oidc",
		ClientID:     "ui-cid",
		ClientSecret: "ui-sec",
	})
	if err != nil || uiProv.Source != contracts.OIDCSourceUI || !uiProv.Editable {
		t.Fatalf("CreateOIDCProvider = (%+v, %v)", uiProv, err)
	}
	provs, err := svc.ListOIDCProviders(ctx)
	if err != nil || len(provs) != 2 || provs[0].ID != "cfg-idp" || provs[1].ID != "ui-idp" {
		t.Fatalf("ListOIDCProviders = (%+v, %v)", provs, err)
	}

	// Settings: scalar writable, config list item locked (409), deployment-only read-only (403), secret masked.
	if v, err := settingsSvc.Set(ctx, admin.ID, "global", "", "console.pollInterval", "10s"); err != nil || v.Value != "10s" {
		t.Fatalf("Set(console.pollInterval) = (%+v, %v)", v, err)
	}
	if _, err := settingsSvc.Set(ctx, admin.ID, "global", "", "domains.0.host", "hack.test"); !errors.Is(err, contracts.ErrSettingLocked) {
		t.Fatalf("Set(domains.0.host) = %v, want ErrSettingLocked", err)
	}
	if _, err := settingsSvc.Set(ctx, admin.ID, "global", "", "server.listen", ":9999"); !errors.Is(err, contracts.ErrSettingReadOnly) {
		t.Fatalf("Set(server.listen) = %v, want ErrSettingReadOnly", err)
	}
	if v, err := settingsSvc.Get(ctx, "seed.password", ""); err != nil || !v.Secret || v.Value != "" || !v.HasValue {
		t.Fatalf("Get(seed.password) = (%+v, %v)", v, err)
	}

	// Audit query, verify, dry-run preview, and actual archive.
	page, err := svc.QueryAudit(ctx, admin.ID, contracts.AuditQueryFilter{Limit: 20})
	if err != nil || len(page.Events) == 0 {
		t.Fatalf("QueryAudit = (%d, %v)", len(page.Events), err)
	}
	verifyRep, err := svc.VerifyAuditChain(ctx, admin.ID)
	if err != nil || !verifyRep.Valid {
		t.Fatalf("VerifyAuditChain = (%+v, %v)", verifyRep, err)
	}
	futureCutoff := time.Now().UTC().Add(time.Hour)
	dryRes, err := svc.ArchiveAuditBefore(ctx, admin.ID, futureCutoff, true)
	if err != nil || !dryRes.DryRun || dryRes.ArchivedCount == 0 {
		t.Fatalf("ArchiveAuditBefore(dryRun) = (%+v, %v)", dryRes, err)
	}
	archRes, err := svc.ArchiveAuditBefore(ctx, admin.ID, futureCutoff, false)
	if err != nil || archRes.ArchivedCount == 0 || archRes.ArchiveID == "" {
		t.Fatalf("ArchiveAuditBefore(real) = (%+v, %v)", archRes, err)
	}
	verifyAfter, err := svc.VerifyAuditChain(ctx, admin.ID)
	if err != nil || !verifyAfter.Valid || verifyAfter.ArchivedThroughSeq != archRes.LastSeq {
		t.Fatalf("VerifyAuditChain(after archive) = (%+v, %v)", verifyAfter, err)
	}
}
