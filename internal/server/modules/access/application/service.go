package application

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	modid "github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"

	"github.com/developers-homelab/qalum/internal/server/foundation"
	"github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	accessdb "github.com/developers-homelab/qalum/internal/server/modules/access/database"
	"github.com/developers-homelab/qalum/internal/server/modules/access/domain"
)

// MetaStore is the module-private persistence port implemented by access/database.Store.
type MetaStore interface {
	SetRoleGrantSource(ctx context.Context, principalID, roleID, source string, now time.Time) error
	GetRoleGrantSources(ctx context.Context, principalID string) (map[string]string, error)
	DeleteRoleGrantSource(ctx context.Context, principalID, roleID string) error
	DeletePrincipalGrantSources(ctx context.Context, principalID string) error
	DeleteRoleAllGrantSources(ctx context.Context, roleID string) error
	UpsertOIDCProviderMeta(ctx context.Context, meta accessdb.OIDCProviderMeta, now time.Time) error
	ListOIDCProviderMeta(ctx context.Context) (map[string]accessdb.OIDCProviderMeta, error)
	DeleteOIDCProviderMeta(ctx context.Context, providerID string) error
	DeleteAccountExternalIdentities(ctx context.Context, accountID string) error
}

// Service implements contracts.AccessService and contracts.TunnelCredentialVerifier.
type Service struct {
	stack    *foundation.Stack
	meta     MetaStore
	settings *SettingsService
	oidc     *oidcRuntime
}

// NewService constructs the access application service and wires foundation
// lifecycle hooks into Qalum's EventBus and runtime settings.
func NewService(stack *foundation.Stack, meta MetaStore, settingsSvc *SettingsService) (*Service, error) {
	if stack == nil || meta == nil || settingsSvc == nil {
		return nil, fmt.Errorf("%w: stack, meta store, and settings service are required", contracts.ErrInvalid)
	}
	svc := &Service{
		stack:    stack,
		meta:     meta,
		settings: settingsSvc,
	}
	oidcRT, err := newOIDCRuntime(svc)
	if err != nil {
		return nil, err
	}
	svc.oidc = oidcRT

	stack.SetTTLResolver(func(ctx context.Context, _ string) modid.TTLPolicy {
		return modid.TTLPolicy{
			AccessTTL:   settingsSvc.Duration(ctx, "console.accessTokenTTL"),
			RefreshTTL:  settingsSvc.Duration(ctx, "console.sessionTTL"),
			SessionTTL:  settingsSvc.Duration(ctx, "console.sessionTTL"),
			IdleTimeout: settingsSvc.Duration(ctx, "console.idleTimeout"),
		}
	})
	stack.RegisterSessionRevokedHook(func(ctx context.Context, _ string, accountID, sessionID string) {
		publishAfterCommit(stack, ctx, contracts.SessionRevokedEvent{
			PrincipalID: accountID,
			SessionID:   sessionID,
		})
	})
	stack.RegisterPubKeyRevokedHook(func(ctx context.Context, _ string, keyID string) {
		ownerID := ""
		reason := ""
		if k, err := stack.PubKeyStore.GetKey(ctx, keyID); err == nil {
			ownerID = k.Owner.ID
			reason = k.RevokeReason
		}
		publishAfterCommit(stack, ctx, contracts.KeyRevokedEvent{
			PrincipalID: ownerID,
			KeyID:       keyID,
			Kind:        "device_key",
			Reason:      reason,
		})
	})
	stack.RegisterAPIKeyRevokedHook(func(ctx context.Context, target scope.ScopeRef, keyID string) {
		ownerID := ""
		reason := ""
		if k, err := stack.APIKeyStore.Get(ctx, target, keyID); err == nil {
			ownerID = k.Creator.ID
			reason = k.RevokeReason
		}
		publishAfterCommit(stack, ctx, contracts.KeyRevokedEvent{
			PrincipalID: ownerID,
			KeyID:       keyID,
			Kind:        "api_key",
			Reason:      reason,
		})
	})

	return svc, nil
}

func publishAfterCommit[E any](stack *foundation.Stack, ctx context.Context, ev E) {
	if stack == nil || stack.Events == nil {
		return
	}
	if sc, ok := stack.UOW.Current(ctx); ok {
		_ = sc.OnCompleted(func(hookCtx context.Context, _ uow.Completion) error {
			foundation.Publish(stack.Events, hookCtx, ev)
			return nil
		})
		return
	}
	foundation.Publish(stack.Events, ctx, ev)
}

func (s *Service) now() time.Time {
	return s.stack.Clock().UTC()
}

func (s *Service) LocalAccountsEnabled() bool {
	if s.stack.Config == nil || s.stack.Config.Identity.LocalAccounts == nil {
		return true
	}
	return *s.stack.Config.Identity.LocalAccounts
}

func (s *Service) bindSystem(ctx context.Context) (context.Context, error) {
	return s.stack.BindSystem(ctx)
}

func (s *Service) bindActor(ctx context.Context, actorID string) (context.Context, error) {
	if strings.TrimSpace(actorID) == "" {
		return nil, contracts.ErrUnauthorized
	}
	return s.stack.BindUser(ctx, actorID)
}

func (s *Service) requirePerm(ctx context.Context, actorID, perm string) (context.Context, error) {
	actorCtx, err := s.bindActor(ctx, actorID)
	if err != nil {
		return nil, err
	}
	if err := s.stack.Authorizer.Authorize(actorCtx, perm); err != nil {
		if errors.Is(err, scope.ErrDenied) {
			return nil, contracts.ErrForbidden
		}
		return nil, err
	}
	return actorCtx, nil
}

func (s *Service) requireAllows(ctx context.Context, actorID, perm, ownerID string) (context.Context, error) {
	actorCtx, err := s.bindActor(ctx, actorID)
	if err != nil {
		return nil, err
	}
	eff, err := s.effectivePermMap(actorCtx, actorID)
	if err != nil {
		return nil, err
	}
	if !foundation.Allows(eff, perm, actorID, ownerID) {
		return nil, contracts.ErrForbidden
	}
	return actorCtx, nil
}

func (s *Service) effectivePermMap(ctx context.Context, principalID string) (map[string]bool, error) {
	list, err := s.effectivePermList(ctx, principalID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(list))
	for _, p := range list {
		out[p] = true
	}
	return out, nil
}

// effectivePermList evaluates principalID's effective permissions against
// PolicyStore + PolicyRegistry using ctx directly (without rebinding ScopeBinding
// on an active UOW, preventing UOW_IDENTITY_MISMATCH when an admin or system
// transaction inspects another principal's permissions).
func (s *Service) effectivePermList(ctx context.Context, principalID string) ([]string, error) {
	if _, ok := uow.Current(ctx); !ok {
		var out []string
		err := s.stack.UOW.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
			var err error
			out, err = s.effectivePermList(work, principalID)
			return err
		})
		return out, err
	}
	pRef := scope.PrincipalRef{Kind: "user", ID: principalID}
	roleIDs, err := s.stack.PolicyStore.PrincipalRoleIDs(ctx, foundation.HostScopeRef, pRef)
	if err != nil {
		return nil, err
	}
	defs := s.stack.PolicyRegistry.All()
	explicitlyDenied := make(map[string]bool, len(defs))
	allowedSet := make(map[string]bool, len(defs))
	for _, d := range defs {
		rules, err := s.stack.PolicyStore.SnapshotRules(ctx, foundation.HostScopeRef, pRef, roleIDs, d.Code)
		if err != nil {
			return nil, err
		}
		if policy.RulesExplicitlyDenied(rules) {
			explicitlyDenied[d.Code] = true
		}
		if policy.Allowed(rules) {
			allowedSet[d.Code] = true
		}
	}
	var effective []string
	for _, d := range defs {
		if !allowedSet[d.Code] {
			continue
		}
		blocked := false
		for _, anc := range s.stack.PolicyRegistry.Ancestors(d.Code) {
			if explicitlyDenied[anc] {
				blocked = true
				break
			}
		}
		if !blocked {
			effective = append(effective, d.Code)
		}
	}
	return effective, nil
}

func (s *Service) principalHasPerm(ctx context.Context, principalID, perm string) (bool, error) {
	pRef := scope.PrincipalRef{Kind: "user", ID: principalID}
	roleIDs, err := s.stack.PolicyStore.PrincipalRoleIDs(ctx, foundation.HostScopeRef, pRef)
	if err != nil {
		return false, err
	}
	for _, anc := range s.stack.PolicyRegistry.Ancestors(perm) {
		ancRules, err := s.stack.PolicyStore.SnapshotRules(ctx, foundation.HostScopeRef, pRef, roleIDs, anc)
		if err != nil {
			return false, err
		}
		if policy.RulesExplicitlyDenied(ancRules) {
			return false, nil
		}
	}
	rules, err := s.stack.PolicyStore.SnapshotRules(ctx, foundation.HostScopeRef, pRef, roleIDs, perm)
	if err != nil {
		return false, err
	}
	return policy.Allowed(rules), nil
}

// EffectivePermissions implements contracts.AccessService.
func (s *Service) EffectivePermissions(ctx context.Context, principalID string) (map[string]bool, error) {
	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return nil, err
	}
	var out map[string]bool
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		var e error
		out, e = s.effectivePermMap(work, principalID)
		return e
	})
	return out, err
}

// PermissionsOf implements contracts.TunnelCredentialVerifier.
func (s *Service) PermissionsOf(ctx context.Context, principalID string) (map[string]bool, error) {
	return s.EffectivePermissions(ctx, principalID)
}

// VerifyOwnerActive implements contracts.TunnelCredentialVerifier.
func (s *Service) VerifyOwnerActive(ctx context.Context, principalID string) (contracts.Account, error) {
	acc, err := s.GetAccount(ctx, principalID)
	if err != nil {
		return contracts.Account{}, err
	}
	if acc.Status == contracts.StatusSuspended {
		return contracts.Account{}, contracts.ErrAccountSuspended
	}
	if acc.Status != contracts.StatusActive {
		return contracts.Account{}, contracts.ErrUnauthorized
	}
	return acc, nil
}

func (s *Service) mapAccountWithRoles(ctx context.Context, acc modid.Account) (contracts.Account, error) {
	roleIDs, err := s.stack.PolicyStore.PrincipalRoleIDs(ctx, foundation.HostScopeRef, scope.PrincipalRef{
		Kind: "user",
		ID:   acc.ID,
	})
	if err != nil {
		return contracts.Account{}, err
	}
	roles := make([]string, 0, len(roleIDs))
	for _, rid := range roleIDs {
		r, rerr := s.stack.PolicyStore.GetRole(ctx, foundation.HostScopeRef, rid)
		if rerr == nil {
			roles = append(roles, r.Name)
		} else {
			roles = append(roles, rid)
		}
	}
	perms, err := s.effectivePermList(ctx, acc.ID)
	if err != nil {
		return contracts.Account{}, err
	}
	emailVerified := false
	if acc.Email != "" {
		if acc.PasswordHash != "" {
			emailVerified = true
		} else if ext, ok := s.meta.(oidcMetaStore); ok {
			if links, lerr := ext.ListAccountExternalIdentities(ctx, acc.ID); lerr == nil {
				for _, l := range links {
					if l.EmailVerified && strings.EqualFold(l.Email, acc.Email) {
						emailVerified = true
						break
					}
				}
			}
		}
	}
	return contracts.Account{
		ID:            acc.ID,
		Username:      acc.Username,
		Email:         acc.Email,
		EmailVerified: emailVerified,
		DisplayName:   domain.DisplayNameOrFallback(acc.DisplayName, acc.Username, acc.Email, acc.ID),
		Status:        domain.MapStateToStatus(string(acc.State)),
		HasPassword:   acc.PasswordHash != "",
		Roles:         roles,
		Permissions:   perms,
		CreatedAt:     acc.CreatedAt,
		UpdatedAt:     acc.UpdatedAt,
	}, nil
}

// activeHoldersOfPerm lists all active account IDs that currently hold perm
// (via role grants or direct user grants), without branching on role names (AUTH-072).
func (s *Service) activeHoldersOfPerm(ctx context.Context, perm string) ([]string, error) {
	accounts, err := s.stack.IdentityStore.ListAccounts(ctx, foundation.HostTenantID, modid.StateActive)
	if err != nil {
		return nil, err
	}
	var holders []string
	for _, acc := range accounts {
		ok, err := s.principalHasPerm(ctx, acc.ID, perm)
		if err != nil {
			return nil, err
		}
		if ok {
			holders = append(holders, acc.ID)
		}
	}
	return holders, nil
}

// ApplySeed implements AUTH-080..AUTH-084 startup administrator seeding.
func (s *Service) ApplySeed(ctx context.Context) (contracts.SeedResult, error) {
	seed := s.stack.Config.Seed
	username := strings.TrimSpace(seed.Username)
	if username == "" && seed.Password == "" {
		if seed.ResetAdmin {
			return contracts.SeedResult{}, fmt.Errorf("%w: seed needs both username and password", contracts.ErrInvalid)
		}
		return contracts.SeedResult{Reason: "no seed configured"}, nil
	}
	if username == "" || seed.Password == "" {
		return contracts.SeedResult{}, fmt.Errorf("%w: seed needs both username and password", contracts.ErrInvalid)
	}
	if !s.LocalAccountsEnabled() {
		return contracts.SeedResult{Reason: "local accounts are disabled"}, nil
	}
	if utf8.RuneCountInString(seed.Password) < domain.MinPasswordLength {
		slog.WarnContext(ctx, "seed.password is shorter than the minimum password length",
			"username", username,
			"min_length", domain.MinPasswordLength)
	}
	if err := domain.ValidatePassword(seed.Password); err != nil {
		return contracts.SeedResult{}, err
	}

	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return contracts.SeedResult{}, err
	}

	var result contracts.SeedResult
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		if !seed.ResetAdmin {
			holders, err := s.activeHoldersOfPerm(work, foundation.PermRolesAssign)
			if err != nil {
				return err
			}
			if len(holders) > 0 {
				result = contracts.SeedResult{Reason: "an active administrator already exists"}
				return nil
			}
		}

		acc, err := s.upsertSeedAdminInUOW(work, username, seed.Password, seed.DisplayName())
		if err != nil {
			return err
		}
		if err := s.recordAuditInUOW(work, acc.ID, "", "seed_admin_applied", map[string]any{
			"username": username,
			"reset":    seed.ResetAdmin,
		}); err != nil {
			return err
		}
		result = contracts.SeedResult{Applied: true, PrincipalID: acc.ID}
		return nil
	})
	return result, err
}

// SeedAdminOffline creates or updates an active administrator account for cmd/seedadmin.
func (s *Service) SeedAdminOffline(ctx context.Context, username, password, displayName string) (contracts.Account, error) {
	username = strings.TrimSpace(username)
	if username == "" || password == "" {
		return contracts.Account{}, fmt.Errorf("%w: username and password are required", contracts.ErrInvalid)
	}
	if err := domain.ValidatePassword(password); err != nil {
		return contracts.Account{}, err
	}
	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return contracts.Account{}, err
	}
	var out contracts.Account
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		acc, err := s.upsertSeedAdminInUOW(work, username, password, displayName)
		if err != nil {
			return err
		}
		out, err = s.mapAccountWithRoles(work, acc)
		return err
	})
	return out, err
}

func (s *Service) upsertSeedAdminInUOW(work context.Context, username, password, displayName string) (modid.Account, error) {
	if strings.TrimSpace(displayName) == "" {
		displayName = username
	}
	existing, err := s.stack.IdentityStore.FindAccountByIdentifier(work, foundation.HostTenantID, username)
	var acc modid.Account
	switch {
	case err == nil:
		acc = existing
		if acc.State != modid.StateActive {
			acc, err = s.stack.IdentityStore.UpdateAccountState(work, foundation.HostTenantID, acc.ID, modid.StateActive, acc.Revision, s.now())
			if err != nil {
				return modid.Account{}, err
			}
		}
		acc, err = s.stack.Identity.ResetPasswordSystem(work, foundation.HostTenantID, acc.ID, password)
		if err != nil {
			return modid.Account{}, mapIdentityErr(err)
		}
		if displayName != "" && displayName != acc.DisplayName {
			acc, err = s.stack.IdentityStore.UpdateAccountProfile(work, foundation.HostTenantID, acc.ID, displayName, nil, foundation.HostTenantID, acc.Revision, s.now())
			if err != nil {
				return modid.Account{}, err
			}
		}
	case errors.Is(err, modid.ErrNotFound):
		acc, err = s.stack.Identity.Register(work, modid.RegisterRequest{
			TenantID:     foundation.HostTenantID,
			Username:     username,
			DisplayName:  displayName,
			Password:     password,
			InitialState: modid.StateActive,
		})
		if err != nil {
			return modid.Account{}, mapIdentityErr(err)
		}
	default:
		return modid.Account{}, err
	}

	pRef := scope.PrincipalRef{Kind: "user", ID: acc.ID}
	for _, rid := range []string{foundation.RoleAdmin, foundation.RoleUser} {
		if err := s.stack.PolicyStore.AssignRole(work, policy.RoleAssignment{
			Scope:     foundation.HostScopeRef,
			Principal: pRef,
			RoleID:    rid,
		}); err != nil {
			return modid.Account{}, err
		}
		if err := s.meta.SetRoleGrantSource(work, acc.ID, rid, contracts.GrantSourceSeed, s.now()); err != nil {
			return modid.Account{}, err
		}
	}
	return acc, nil
}

// allowPermAuthorizer wraps a base Authorizer to satisfy one specific panGOlin
// internal permission code after access has already enforced Qalum's exact
// granular permission (for example apikeys:revoke vs apikeys:create).
type allowPermAuthorizer struct {
	base    policy.Authorizer
	granted string
}

func (a allowPermAuthorizer) Authorize(ctx context.Context, permission string) error {
	if permission == a.granted {
		return nil
	}
	if a.base == nil {
		return scope.ErrDenied
	}
	return a.base.Authorize(ctx, permission)
}

var _ contracts.AccessService = (*Service)(nil)
var _ contracts.TunnelCredentialVerifier = (*Service)(nil)
