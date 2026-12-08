//go:build integration

package foundation_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/modules/identity/oidc"
	"github.com/pangolin-framework/pangolin/modules/pubkeyauth"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/server/foundation"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

func openTestStack(t *testing.T) *foundation.Stack {
	t.Helper()
	cfg := &config.Config{
		Server:  config.ServerConfig{DataDir: t.TempDir()},
		Control: config.ControlConfig{Host: "control.example.test"},
	}
	fastPW := modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8}
	stack, err := foundation.Open(context.Background(), foundation.Options{
		Config:                          cfg,
		PasswordParams:                  &fastPW,
		AllowLoopbackOIDC:               true,
		AllowInsecureLoopbackOIDCForDev: true,
	})
	if err != nil {
		t.Fatalf("foundation.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := stack.Close(); err != nil {
			t.Errorf("stack.Close: %v", err)
		}
	})
	return stack
}

func TestFoundationOpenMigrationsRolesAndPermissions(t *testing.T) {
	ctx := context.Background()
	stack := openTestStack(t)

	if got := len(foundation.PermissionDefinitions()); got != 33 {
		t.Fatalf("shipped permission count = %d, want 33", got)
	}
	if got := len(foundation.DefinedPermissionCodes()); got != 33 {
		t.Fatalf("policy registry permission count = %d, want 33", got)
	}

	roles, err := stack.PolicyStore.ListRoles(ctx, foundation.HostScopeRef)
	if err != nil {
		t.Fatalf("ListRoles: %v", err)
	}
	if len(roles) != 2 {
		t.Fatalf("built-in role count = %d, want 2 (admin, user)", len(roles))
	}
	adminGrants, err := stack.PolicyStore.ListGrants(ctx, foundation.HostScopeRef, policy.ProviderRole, foundation.RoleAdmin)
	if err != nil {
		t.Fatalf("ListGrants(admin): %v", err)
	}
	if len(adminGrants) != 33 {
		t.Fatalf("admin grant count = %d, want 33", len(adminGrants))
	}
	userGrants, err := stack.PolicyStore.ListGrants(ctx, foundation.HostScopeRef, policy.ProviderRole, foundation.RoleUser)
	if err != nil {
		t.Fatalf("ListGrants(user): %v", err)
	}
	if len(userGrants) == 0 || len(userGrants) >= len(adminGrants) {
		t.Fatalf("unexpected user grant count = %d", len(userGrants))
	}
}

func TestFoundationUOWCrossStoreCommitAndRollback(t *testing.T) {
	ctx := context.Background()
	stack := openTestStack(t)

	sysCtx, err := stack.BindSystem(ctx)
	if err != nil {
		t.Fatalf("BindSystem: %v", err)
	}

	// Commit path across identity + policy + audit inside a single UOW transaction.
	var createdID string
	err = stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		acc, err := stack.Identity.Register(work, modid.RegisterRequest{
			TenantID:     foundation.HostTenantID,
			Username:     "admin1",
			DisplayName:  "Admin One",
			Password:     "CorrectHorseBattery1!",
			InitialState: modid.StateActive,
		})
		if err != nil {
			return err
		}
		createdID = acc.ID
		if err := stack.PolicyStore.AssignRole(work, policy.RoleAssignment{
			Scope:     foundation.HostScopeRef,
			Principal: scope.PrincipalRef{Kind: "user", ID: acc.ID},
			RoleID:    foundation.RoleAdmin,
		}); err != nil {
			return err
		}
		rec := audit.Record{
			Action:   "principal_created",
			Resource: "principal:" + acc.ID,
			Result:   "ok",
			Trace:    "test-uow-commit",
		}
		rec.Extra.Set("subject_id", acc.ID)
		_, err = stack.Audit.Record(work, rec)
		return err
	})
	if err != nil {
		t.Fatalf("UOW commit: %v", err)
	}
	if _, err := stack.IdentityStore.GetAccount(ctx, foundation.HostTenantID, createdID); err != nil {
		t.Fatalf("GetAccount after commit: %v", err)
	}
	report, err := stack.Audit.VerifyChain(sysCtx, foundation.HostTenantID)
	if err != nil || !report.Valid || report.VerifiedCount != 1 {
		t.Fatalf("VerifyChain = (%+v, %v), want valid count=1", report, err)
	}

	// Rollback path: returning an error rolls back account + role + audit atomically.
	sentinel := errors.New("abort-tx")
	var rolledID string
	err = stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		acc, err := stack.Identity.Register(work, modid.RegisterRequest{
			TenantID:     foundation.HostTenantID,
			Username:     "rolledback",
			Password:     "CorrectHorseBattery1!",
			InitialState: modid.StateActive,
		})
		if err != nil {
			return err
		}
		rolledID = acc.ID
		if err := stack.PolicyStore.AssignRole(work, policy.RoleAssignment{
			Scope:     foundation.HostScopeRef,
			Principal: scope.PrincipalRef{Kind: "user", ID: acc.ID},
			RoleID:    foundation.RoleUser,
		}); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("UOW rollback err = %v, want sentinel", err)
	}
	if _, err := stack.IdentityStore.GetAccount(ctx, foundation.HostTenantID, rolledID); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("rolled-back account still exists: %v", err)
	}
}

func TestFoundationAPIKeyPrefixAndPubKeyProtocolInterop(t *testing.T) {
	ctx := context.Background()
	stack := openTestStack(t)

	// Create active admin user without email (AllowOptionalEmail).
	acc, err := stack.Identity.Register(ctx, modid.RegisterRequest{
		TenantID:     foundation.HostTenantID,
		Username:     "alice",
		Password:     "CorrectHorseBattery1!",
		InitialState: modid.StateActive,
	})
	if err != nil {
		t.Fatalf("Register(optional email): %v", err)
	}
	if err := stack.PolicyStore.AssignRole(ctx, policy.RoleAssignment{
		Scope:     foundation.HostScopeRef,
		Principal: scope.PrincipalRef{Kind: "user", ID: acc.ID},
		RoleID:    foundation.RoleUser,
	}); err != nil {
		t.Fatalf("AssignRole: %v", err)
	}

	userCtx, err := stack.BindUser(ctx, acc.ID)
	if err != nil {
		t.Fatalf("BindUser: %v", err)
	}

	// APIKey uses Qalum's pthk_ prefix and enforces creator permissions.
	issued, err := stack.APIKey.Create(userCtx, stack.Authorizer, apikey.CreateRequest{
		Name:        "ci-tunnel",
		Permissions: []string{foundation.PermTunnelsRead},
	})
	if err != nil {
		t.Fatalf("APIKey.Create: %v", err)
	}
	if !strings.HasPrefix(issued.Secret, "pthk_") {
		t.Fatalf("APIKey secret = %q, want pthk_ prefix", issued.Secret)
	}

	// PubKeyAuth verifies signatures generated by existing pkg/protocol helpers bit-for-bit.
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	imported, err := stack.PubKey.ImportKey(userCtx, nil, pubkeyauth.ImportKeyRequest{
		PublicKey: pub,
		Hostname:  "laptop",
		Label:     "dev",
	})
	if err != nil {
		t.Fatalf("PubKey.ImportKey: %v", err)
	}

	// 1. Control Channel Challenge interop (including padded base64 tolerance).
	ch1, err := stack.PubKey.IssueChallenge(ctx, imported.ID)
	if err != nil {
		t.Fatalf("IssueChallenge(1): %v", err)
	}
	rawNonce1, err := base64.RawURLEncoding.DecodeString(ch1.Challenge)
	if err != nil {
		t.Fatalf("decode challenge: %v", err)
	}
	msg1 := protocol.ChallengeMessage("control.example.test", imported.ID, rawNonce1)
	sig1 := ed25519.Sign(priv, msg1)
	req1, _ := http.NewRequest(http.MethodGet, "https://control.example.test/connect", nil)
	req1.Header.Set(protocol.HeaderDeviceKeyID, imported.ID)
	req1.Header.Set(protocol.HeaderChallenge, base64.URLEncoding.EncodeToString(rawNonce1))
	req1.Header.Set(protocol.HeaderSignature, base64.URLEncoding.EncodeToString(sig1))
	key1, _, err := stack.PubKey.VerifyChallengeRequest(ctx, req1)
	if err != nil || key1.ID != imported.ID {
		t.Fatalf("VerifyChallengeRequest = (%+v, %v)", key1, err)
	}

	// 2. HTTP management request signing interop via protocol.SignRequest.
	ch2, err := stack.PubKey.IssueChallenge(ctx, imported.ID)
	if err != nil {
		t.Fatalf("IssueChallenge(2): %v", err)
	}
	rawNonce2, err := base64.RawURLEncoding.DecodeString(ch2.Challenge)
	if err != nil {
		t.Fatalf("decode challenge 2: %v", err)
	}
	body := []byte(`{"label":"updated"}`)
	req2, _ := http.NewRequest(http.MethodPost, "https://control.example.test/v1/console/me?a=1", bytes.NewReader(body))
	protocol.SignRequest(req2, body, imported.ID, priv, rawNonce2)
	key2, _, err := stack.PubKey.VerifyHTTPRequest(ctx, req2)
	if err != nil || key2.ID != imported.ID {
		t.Fatalf("VerifyHTTPRequest = (%+v, %v)", key2, err)
	}
}

func TestFoundationOIDCStateStoreAtomicTake(t *testing.T) {
	ctx := context.Background()
	stack := openTestStack(t)

	now := time.Now().UTC()
	st := oidc.AuthState{
		TenantID:     foundation.HostTenantID,
		ProviderID:   "idp1",
		Nonce:        "n1",
		CodeVerifier: "v1",
		ExpiresAt:    now.Add(5 * time.Minute),
	}
	if err := stack.Cache.OIDCStateStore.PutState(ctx, "st-1", st); err != nil {
		t.Fatalf("PutState: %v", err)
	}
	got, ok, err := stack.Cache.OIDCStateStore.TakeState(ctx, "st-1")
	if err != nil || !ok || got.Nonce != "n1" {
		t.Fatalf("TakeState(1) = (%+v, %v, %v)", got, ok, err)
	}
	if _, ok, err := stack.Cache.OIDCStateStore.TakeState(ctx, "st-1"); err != nil || ok {
		t.Fatalf("TakeState(2) should be single-use, got ok=%v err=%v", ok, err)
	}
}
