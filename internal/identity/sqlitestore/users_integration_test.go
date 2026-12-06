//go:build integration

package sqlitestore

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/identity"
)

// users_test.go drives the account lifecycle of AUTH-040..AUTH-062 against a
// real database: what an unknown sign-in does, what each registration mode
// does with it, and what binding to an existing account requires.

var _ identity.ExternalIdentityStore = (*IdentityStore)(nil)

// stubPasswords is the bind path's proof of ownership (AUTH-051).
type stubPasswords struct {
	accounts map[string]*identity.Principal
	password string
	calls    int
}

func (s *stubPasswords) Authenticate(_ context.Context, username, password, _ string) (*identity.Principal, error) {
	s.calls++
	p, ok := s.accounts[username]
	if !ok || password != s.password {
		return nil, identity.ErrInvalidToken
	}
	return p, nil
}

func newUserService(t *testing.T, mode identity.RegistrationMode) (*PrincipalStore, *identity.UserService, *stubPasswords) {
	t.Helper()
	ps, _, _, store := newStores(t)
	pw := &stubPasswords{accounts: map[string]*identity.Principal{}, password: "correct-horse-battery-staple"}
	return ps, &identity.UserService{
		Principals: ps,
		Identities: NewIdentityStore(store.Ent),
		Roles:      NewRoleStore(store.Ent),
		Passwords:  pw,
		Mode:       mode,
	}, pw
}

func TestAnUnknownSignInAsksRatherThanCreating(t *testing.T) {
	// AUTH-040 and AUTH-050: authenticating at a provider is evidence about an
	// identity, not an instruction to make an account. The callback resolves
	// or it asks; it never provisions as a side effect.
	_, svc, _ := newUserService(t, identity.RegistrationApproval)

	res, err := svc.ResolveOIDC(context.Background(), "idp", "https://idp.example.com", "sub-1")
	if err != nil {
		t.Fatalf("ResolveOIDC: %v", err)
	}
	if res.Principal != nil {
		t.Fatal("an unknown sign-in resolved to a user")
	}
	if !res.NeedsChoice {
		t.Error("the caller was not told to offer the two paths of AUTH-050")
	}
	if !res.CanCreate {
		t.Error("create is open in approval mode; the page would hide a button that works")
	}
}

func TestRegistrationModesDifferOnlyOnCreatingAccounts(t *testing.T) {
	// AUTH-052: three modes. AUTH-053: they govern creation only.
	cases := []struct {
		mode       identity.RegistrationMode
		wantStatus identity.Status
		wantErr    error
		canCreate  bool
	}{
		{identity.RegistrationAuto, identity.StatusActive, nil, true},
		{identity.RegistrationApproval, identity.StatusPendingApproval, identity.ErrAwaitingApproval, true},
		{identity.RegistrationDisabled, "", identity.ErrRegistrationDisabled, false},
	}
	for _, tc := range cases {
		t.Run(string(tc.mode), func(t *testing.T) {
			ps, svc, _ := newUserService(t, tc.mode)
			ctx := context.Background()

			res, err := svc.ResolveOIDC(ctx, "idp", "https://idp.example.com", "sub-1")
			if err != nil {
				t.Fatalf("ResolveOIDC: %v", err)
			}
			if res.CanCreate != tc.canCreate {
				t.Errorf("CanCreate = %v, want %v", res.CanCreate, tc.canCreate)
			}

			p, err := svc.CreateFromOIDC(ctx, "idp", "https://idp.example.com", "sub-1", "New Person", "new@example.com", true)
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("CreateFromOIDC = %v, want %v", err, tc.wantErr)
			}
			if tc.wantErr == nil && err != nil {
				t.Fatalf("CreateFromOIDC: %v", err)
			}
			if tc.mode == identity.RegistrationDisabled {
				if p != nil {
					t.Error("the disabled mode created an account anyway")
				}
				return
			}
			stored, err := ps.PrincipalByID(ctx, p.ID)
			if err != nil {
				t.Fatalf("PrincipalByID: %v", err)
			}
			if stored.Status != tc.wantStatus {
				t.Errorf("status = %q, want %q", stored.Status, tc.wantStatus)
			}
		})
	}
}

// stubProviders is what the user service asks about a provider's own
// registration setting (AUTH-052). A provider absent from the map is one that
// is no longer configured.
type stubProviders map[string]identity.RegistrationMode

func (s stubProviders) RegistrationOf(id string) (identity.RegistrationMode, bool) {
	m, ok := s[id]
	return m, ok
}

func TestAProvidersRegistrationOverridesTheDeploymentMode(t *testing.T) {
	// AUTH-052: identity.registration is the default; a provider that sets its
	// own registration is trusted (or not) independently of it.
	const provider = "idp"
	cases := []struct {
		name       string
		deployment identity.RegistrationMode
		own        identity.RegistrationMode // "" is "none: use the deployment's"
		wantStatus identity.Status
		wantErr    error
		canCreate  bool
	}{
		{"trusted provider under an approval default", identity.RegistrationApproval, identity.RegistrationAuto,
			identity.StatusActive, nil, true},
		{"cautious provider under an auto default", identity.RegistrationAuto, identity.RegistrationApproval,
			identity.StatusPendingApproval, identity.ErrAwaitingApproval, true},
		{"closed provider under an auto default", identity.RegistrationAuto, identity.RegistrationDisabled,
			"", identity.ErrRegistrationDisabled, false},
		{"open provider under a disabled default", identity.RegistrationDisabled, identity.RegistrationAuto,
			identity.StatusActive, nil, true},
		{"no setting inherits auto", identity.RegistrationAuto, "", identity.StatusActive, nil, true},
		{"no setting inherits approval", identity.RegistrationApproval, "",
			identity.StatusPendingApproval, identity.ErrAwaitingApproval, true},
		{"no setting inherits disabled", identity.RegistrationDisabled, "",
			"", identity.ErrRegistrationDisabled, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ps, svc, _ := newUserService(t, tc.deployment)
			svc.Providers = stubProviders{provider: tc.own}
			ctx := context.Background()

			res, err := svc.ResolveOIDC(ctx, provider, "https://idp.example.com", "sub-1")
			if err != nil {
				t.Fatalf("ResolveOIDC: %v", err)
			}
			if res.CanCreate != tc.canCreate {
				t.Errorf("CanCreate = %v, want %v", res.CanCreate, tc.canCreate)
			}

			p, err := svc.CreateFromOIDC(ctx, provider, "https://idp.example.com", "sub-1", "New", "", false)
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("CreateFromOIDC = %v, want %v", err, tc.wantErr)
			}
			if tc.wantErr == nil && err != nil {
				t.Fatalf("CreateFromOIDC: %v", err)
			}
			if tc.wantStatus == "" {
				if p != nil {
					t.Error("a refused registration created an account anyway")
				}
				return
			}
			stored, err := ps.PrincipalByID(ctx, p.ID)
			if err != nil {
				t.Fatalf("PrincipalByID: %v", err)
			}
			if stored.Status != tc.wantStatus {
				t.Errorf("status = %q, want %q", stored.Status, tc.wantStatus)
			}
		})
	}
}

func TestTwoProvidersUnderOneDeploymentDoNotShareASetting(t *testing.T) {
	// The point of a per-provider setting: the company's own IdP lets people
	// straight in while a public one, on the same server, holds them for an
	// administrator.
	_, svc, _ := newUserService(t, identity.RegistrationApproval)
	svc.Providers = stubProviders{"corp": identity.RegistrationAuto, "social": ""}
	ctx := context.Background()

	corp, err := svc.CreateFromOIDC(ctx, "corp", "https://sso.corp.example", "a", "Alice", "", false)
	if err != nil || corp.Status != identity.StatusActive {
		t.Fatalf("corp sign-in = (%+v, %v), want an active account", corp, err)
	}
	if _, err := svc.CreateFromOIDC(ctx, "social", "https://accounts.social.example", "b", "Bob", "", false); !errors.Is(err, identity.ErrAwaitingApproval) {
		t.Fatalf("social sign-in = %v, want ErrAwaitingApproval", err)
	}
}

func TestAProviderThatIsGoneCreatesNothing(t *testing.T) {
	// The create button was offered while the provider existed. If an
	// administrator removed it before the click, the account is not made on the
	// strength of a provider nobody trusts any more -- even under an auto
	// deployment default.
	_, svc, _ := newUserService(t, identity.RegistrationAuto)
	svc.Providers = stubProviders{}
	ctx := context.Background()

	res, err := svc.ResolveOIDC(ctx, "removed", "https://idp.example.com", "sub-1")
	if err != nil {
		t.Fatalf("ResolveOIDC: %v", err)
	}
	if res.CanCreate {
		t.Error("CanCreate = true for a provider that is not configured")
	}
	p, err := svc.CreateFromOIDC(ctx, "removed", "https://idp.example.com", "sub-1", "New", "", false)
	if !errors.Is(err, identity.ErrRegistrationDisabled) || p != nil {
		t.Fatalf("CreateFromOIDC = (%v, %v), want ErrRegistrationDisabled and no account", p, err)
	}
}

func TestBindingToAnExistingAccountWorksInEveryMode(t *testing.T) {
	// AUTH-053: binding does not create a user, and the person proves they own
	// the account, so it is available even where creation is switched off.
	for _, mode := range []identity.RegistrationMode{
		identity.RegistrationAuto, identity.RegistrationApproval, identity.RegistrationDisabled,
	} {
		t.Run(string(mode), func(t *testing.T) {
			ps, svc, pw := newUserService(t, mode)
			ctx := context.Background()
			existing := seedPrincipal(t, ps, "p1", "", "")
			pw.accounts["dev"] = existing

			got, err := svc.BindToExisting(ctx, "https://idp.example.com", "sub-1",
				"dev", pw.password, "203.0.113.9")
			if err != nil {
				t.Fatalf("BindToExisting: %v", err)
			}
			if got.ID != existing.ID {
				t.Errorf("bound to %q, want the existing user %q", got.ID, existing.ID)
			}

			res, err := svc.ResolveOIDC(ctx, "idp", "https://idp.example.com", "sub-1")
			if err != nil {
				t.Fatalf("ResolveOIDC after bind: %v", err)
			}
			if res.Principal == nil || res.Principal.ID != existing.ID {
				t.Errorf("the sign-in does not resolve to the bound user: %+v", res)
			}
		})
	}
}

func TestBindingRequiresThePasswordAndGoesThroughTheRateLimitedPath(t *testing.T) {
	// AUTH-051. Reusing the login service is deliberate: a bind form that
	// checked passwords itself would be a way around the ID-022 limiter.
	ps, svc, pw := newUserService(t, identity.RegistrationApproval)
	ctx := context.Background()
	pw.accounts["dev"] = seedPrincipal(t, ps, "p1", "", "")

	if _, err := svc.BindToExisting(ctx, "https://idp.example.com", "sub-1",
		"dev", "wrong-password", ""); err == nil {
		t.Fatal("a bind was accepted without the account password")
	}
	if pw.calls == 0 {
		t.Error("the bind did not go through the password service")
	}
	// And nothing was bound.
	res, err := svc.ResolveOIDC(ctx, "idp", "https://idp.example.com", "sub-1")
	if err != nil {
		t.Fatalf("ResolveOIDC: %v", err)
	}
	if res.Principal != nil {
		t.Error("a failed bind bound the identity anyway")
	}
}

func TestASignInCannotBeBoundToTwoAccounts(t *testing.T) {
	// Otherwise the second person to bind it acts as the first.
	ps, svc, pw := newUserService(t, identity.RegistrationApproval)
	ctx := context.Background()
	pw.accounts["one"] = seedPrincipal(t, ps, "p1", "", "")
	pw.accounts["two"] = seedPrincipal(t, ps, "p2", "", "")

	if _, err := svc.BindToExisting(ctx, "https://idp.example.com", "sub-1", "one", pw.password, ""); err != nil {
		t.Fatalf("BindToExisting: %v", err)
	}
	if _, err := svc.BindToExisting(ctx, "https://idp.example.com", "sub-1", "two", pw.password, ""); !errors.Is(err, identity.ErrIdentityTaken) {
		t.Fatalf("second bind = %v, want ErrIdentityTaken", err)
	}
}

func TestOneUserMayHoldSeveralSignIns(t *testing.T) {
	// AUTH-041. The old model could not express this: (issuer, subject) was
	// UNIQUE on the principal row itself.
	ps, svc, pw := newUserService(t, identity.RegistrationApproval)
	ctx := context.Background()
	pw.accounts["dev"] = seedPrincipal(t, ps, "p1", "", "")

	for _, issuer := range []string{"https://a.example.com", "https://b.example.com"} {
		if _, err := svc.BindToExisting(ctx, issuer, "sub-1", "dev", pw.password, ""); err != nil {
			t.Fatalf("BindToExisting %s: %v", issuer, err)
		}
	}
	for _, issuer := range []string{"https://a.example.com", "https://b.example.com"} {
		res, err := svc.ResolveOIDC(ctx, "idp", issuer, "sub-1")
		if err != nil {
			t.Fatalf("ResolveOIDC %s: %v", issuer, err)
		}
		if res.Principal == nil || res.Principal.ID != "p1" {
			t.Errorf("%s did not resolve to p1: %+v", issuer, res)
		}
	}
}

func TestAPendingUserCannotLogInUntilApproved(t *testing.T) {
	// AUTH-054: the account exists so an administrator has something to act
	// on, and does nothing until they do.
	ps, svc, _ := newUserService(t, identity.RegistrationApproval)
	ctx := context.Background()

	p, err := svc.CreateFromOIDC(ctx, "idp", "https://idp.example.com", "sub-1", "New", "", false)
	if !errors.Is(err, identity.ErrAwaitingApproval) {
		t.Fatalf("CreateFromOIDC = %v, want ErrAwaitingApproval", err)
	}
	if _, err := svc.ResolveOIDC(ctx, "idp", "https://idp.example.com", "sub-1"); !errors.Is(err, identity.ErrAwaitingApproval) {
		t.Fatalf("ResolveOIDC = %v, want ErrAwaitingApproval", err)
	}

	pending, err := ps.ListPrincipals(ctx, identity.PrincipalFilter{Status: identity.StatusPendingApproval, OldestFirst: true})
	if err != nil {
		t.Fatalf("ListPrincipals(pending): %v", err)
	}
	if len(pending.Principals) != 1 || pending.Principals[0].ID != p.ID {
		t.Fatalf("pending = %v, want the one new account", pending.Principals)
	}

	if _, err := svc.Approve(ctx, p.ID); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	res, err := svc.ResolveOIDC(ctx, "idp", "https://idp.example.com", "sub-1")
	if err != nil {
		t.Fatalf("ResolveOIDC after approval: %v", err)
	}
	if res.Principal == nil || res.Principal.ID != p.ID {
		t.Errorf("the approved account does not resolve: %+v", res)
	}
}

func TestRejectingAPendingUserLetsThemAskAgain(t *testing.T) {
	// Rejection deletes rather than suspends: a suspended row would keep the
	// sign-in bound, so the same person coming back would be told their
	// account is suspended instead of being able to ask again.
	_, svc, _ := newUserService(t, identity.RegistrationApproval)
	ctx := context.Background()

	p, _ := svc.CreateFromOIDC(ctx, "idp", "https://idp.example.com", "sub-1", "New", "", false)
	if err := svc.Reject(ctx, p.ID); err != nil {
		t.Fatalf("Reject: %v", err)
	}
	res, err := svc.ResolveOIDC(ctx, "idp", "https://idp.example.com", "sub-1")
	if err != nil {
		t.Fatalf("ResolveOIDC after rejection: %v", err)
	}
	if !res.NeedsChoice {
		t.Errorf("a rejected sign-in is stuck rather than able to ask again: %+v", res)
	}
}

func TestApprovingSomethingThatIsNotPendingIsRefused(t *testing.T) {
	ps, svc, _ := newUserService(t, identity.RegistrationApproval)
	seedPrincipal(t, ps, "p1", "", "")
	if _, err := svc.Approve(context.Background(), "p1"); err == nil {
		t.Fatal("an already-active account was approved")
	}
	if err := svc.Reject(context.Background(), "p1"); err == nil {
		t.Fatal("an already-active account was rejected out of existence")
	}
}

func TestANewOIDCAccountGetsTheUserRoleAndNothingMore(t *testing.T) {
	// AUTH-071: two roles ship, and a self-registered account is not an
	// administrator.
	ps, svc, _ := newUserService(t, identity.RegistrationAuto)
	ctx := context.Background()
	resolver := NewPermissions(psDB(ps))

	p, err := svc.CreateFromOIDC(ctx, "idp", "https://idp.example.com", "sub-1", "New", "", false)
	if err != nil {
		t.Fatalf("CreateFromOIDC: %v", err)
	}
	perms, err := resolver.PermissionsOf(ctx, p.ID)
	if err != nil {
		t.Fatalf("PermissionsOf: %v", err)
	}
	if !perms.Has(identity.PermTunnelsRead) {
		t.Error("a new account cannot even list its own tunnels")
	}
	if perms.Has(identity.PermUsersDelete) || perms.Has(identity.PermRolesAssign) {
		t.Errorf("a self-registered account came out an administrator: %v", perms.Sorted())
	}
}

func TestUnbindRefusesToLockAnAccountOut(t *testing.T) {
	// An account with no password and no sign-in is not "more secure", it is a
	// support ticket.
	ps, svc, pw := newUserService(t, identity.RegistrationApproval)
	ctx := context.Background()
	pw.accounts["dev"] = seedPrincipal(t, ps, "p1", "", "")
	if _, err := svc.BindToExisting(ctx, "https://idp.example.com", "sub-1", "dev", pw.password, ""); err != nil {
		t.Fatalf("BindToExisting: %v", err)
	}
	ids := NewIdentityStore(psDB(ps))
	bound, err := ids.IdentitiesByPrincipal(ctx, "p1")
	if err != nil || len(bound) != 1 {
		t.Fatalf("IdentitiesByPrincipal = %v, %v", bound, err)
	}

	err = svc.Unbind(ctx, "p1", bound[0].ID, false)
	if err == nil {
		t.Error("unbinding the only sign-in of a password-less account was allowed")
	} else if strings.Contains(err.Error(), "set a password") {
		// A password-less account is one made through an identity provider,
		// and nothing lets it set one: the refusal must not send the user
		// looking for a way out that does not exist.
		t.Errorf("refusal = %q; it points at setting a password, which this account cannot do", err)
	}
	if err := svc.Unbind(ctx, "p1", bound[0].ID, true); err != nil {
		t.Errorf("unbinding with a password to fall back on: %v", err)
	}
}
