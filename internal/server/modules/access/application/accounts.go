package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	modid "github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/ratelimit"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"

	"github.com/developers-homelab/qalum/internal/server/foundation"
	"github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	"github.com/developers-homelab/qalum/internal/server/modules/access/domain"
)

func mapThrottleErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ratelimit.ErrInvalid) {
		return fmt.Errorf("%w: %v", contracts.ErrInvalid, err)
	}
	return fmt.Errorf("%w: %v", contracts.ErrUnavailable, err)
}

// LoginPassword authenticates a local account with brute-force throttling.
// Per CN-019, suspended, rejected, unknown, and wrong-password attempts all
// return contracts.ErrUnauthorized (401) so account status is never enumerated.
func (s *Service) LoginPassword(ctx context.Context, identifier, password, clientIP, userAgent string) (contracts.AuthTokens, error) {
	if !s.LocalAccountsEnabled() {
		return contracts.AuthTokens{}, contracts.ErrLocalAccountsDisabled
	}
	identifier = strings.TrimSpace(identifier)
	if identifier == "" || password == "" {
		return contracts.AuthTokens{}, contracts.ErrUnauthorized
	}

	sourceKey := strings.TrimSpace(clientIP)
	if sourceKey == "" {
		sourceKey = "unknown"
	}
	if s.stack.LoginThrottler != nil {
		dec, err := s.stack.LoginThrottler.Reserve(ctx, foundation.HostTenantID, identifier, sourceKey)
		if err != nil {
			return contracts.AuthTokens{}, mapThrottleErr(err)
		}
		if !dec.Allowed {
			return contracts.AuthTokens{}, &contracts.ThrottledError{
				RetryAfter: dec.RetryAfter,
				Dimension:  dec.Dimension,
			}
		}
	}

	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return contracts.AuthTokens{}, err
	}

	var out contracts.AuthTokens
	var loginErr error
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		tokens, err := s.stack.Identity.Login(work, modid.LoginRequest{
			TenantID:   foundation.HostTenantID,
			Identifier: identifier,
			Password:   password,
			ClientIP:   clientIP,
			UserAgent:  userAgent,
		})
		if err != nil {
			loginErr = err
			// Record login failure audit inside a clean transaction (do not abort UOW).
			_ = s.recordAuditInUOW(work, "", "", "console_login_failure", map[string]any{
				"identifier": identifier,
				"client_ip":  clientIP,
			})
			return nil
		}
		accView, err := s.mapAccountWithRoles(work, tokens.Account)
		if err != nil {
			return err
		}
		if err := s.recordAuditInUOW(work, accView.ID, "", "console_login", map[string]any{
			"method":     "password",
			"session_id": tokens.SessionID,
			"client_ip":  clientIP,
		}); err != nil {
			return err
		}
		out = contracts.AuthTokens{
			Account:      accView,
			SessionID:    tokens.SessionID,
			SessionToken: tokens.SessionToken,
			AccessToken:  tokens.AccessToken,
			RefreshToken: tokens.RefreshToken,
			ExpiresAt:    tokens.ExpiresAt,
		}
		return nil
	})
	if err != nil {
		return contracts.AuthTokens{}, err
	}
	if loginErr != nil {
		switch {
		case errors.Is(loginErr, modid.ErrAccountPending):
			return contracts.AuthTokens{}, contracts.ErrAccountPending
		case errors.Is(loginErr, modid.ErrAccountSuspended), errors.Is(loginErr, modid.ErrInvalidCredentials):
			// CN-019: suspended account returns 401 identically to bad credentials.
			return contracts.AuthTokens{}, contracts.ErrUnauthorized
		default:
			return contracts.AuthTokens{}, contracts.ErrUnauthorized
		}
	}
	if s.stack.LoginThrottler != nil {
		_ = s.stack.LoginThrottler.RecordSuccess(ctx, foundation.HostTenantID, identifier, sourceKey)
	}
	return out, nil
}

// VerifyLocalPassword verifies local account credentials with LoginThrottler
// enforcement and Argon2id password verification without creating or revoking a
// session or writing console_login/console_logout audits.
func (s *Service) VerifyLocalPassword(ctx context.Context, identifier, password, clientIP string) (contracts.Account, error) {
	if !s.LocalAccountsEnabled() {
		return contracts.Account{}, contracts.ErrLocalAccountsDisabled
	}
	identifier = strings.TrimSpace(identifier)
	if identifier == "" || password == "" {
		return contracts.Account{}, contracts.ErrUnauthorized
	}

	sourceKey := strings.TrimSpace(clientIP)
	if sourceKey == "" {
		sourceKey = "unknown"
	}
	if s.stack.LoginThrottler != nil {
		dec, err := s.stack.LoginThrottler.Reserve(ctx, foundation.HostTenantID, identifier, sourceKey)
		if err != nil {
			return contracts.Account{}, mapThrottleErr(err)
		}
		if !dec.Allowed {
			return contracts.Account{}, &contracts.ThrottledError{
				RetryAfter: dec.RetryAfter,
				Dimension:  dec.Dimension,
			}
		}
	}

	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return contracts.Account{}, err
	}
	var out contracts.Account
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		acc, err := s.stack.IdentityStore.FindAccountByIdentifier(work, foundation.HostTenantID, identifier)
		if err != nil {
			if errors.Is(err, modid.ErrNotFound) {
				return contracts.ErrUnauthorized
			}
			return err
		}
		if acc.PasswordHash == "" {
			return contracts.ErrUnauthorized
		}
		ok, verr := modid.VerifyPassword(password, acc.PasswordHash)
		if verr != nil || !ok {
			return contracts.ErrUnauthorized
		}
		switch acc.State {
		case modid.StatePending:
			return contracts.ErrAccountPending
		case modid.StateSuspended:
			return contracts.ErrAccountSuspended
		case modid.StateActive:
			out, err = s.mapAccountWithRoles(work, acc)
			return err
		default:
			return contracts.ErrUnauthorized
		}
	})
	if err != nil {
		return contracts.Account{}, err
	}
	if s.stack.LoginThrottler != nil {
		_ = s.stack.LoginThrottler.RecordSuccess(ctx, foundation.HostTenantID, identifier, sourceKey)
	}
	return out, nil
}

// RefreshSession rotates an opaque refresh token and audits replay family revocation (CN-014).
func (s *Service) RefreshSession(ctx context.Context, refreshToken, clientIP, userAgent string) (contracts.AuthTokens, error) {
	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		return contracts.AuthTokens{}, contracts.ErrUnauthorized
	}
	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return contracts.AuthTokens{}, err
	}
	var out contracts.AuthTokens
	var refErr error
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		tokens, err := s.stack.Identity.Refresh(work, refreshToken, clientIP)
		if err != nil {
			refErr = err
			if errors.Is(err, modid.ErrRefreshReplay) {
				_ = s.recordAuditInUOW(work, "", "", "console_refresh_reuse", map[string]any{
					"client_ip": clientIP,
				})
			}
			return nil
		}
		accView, err := s.mapAccountWithRoles(work, tokens.Account)
		if err != nil {
			return err
		}
		out = contracts.AuthTokens{
			Account:      accView,
			SessionID:    tokens.SessionID,
			SessionToken: tokens.SessionToken,
			AccessToken:  tokens.AccessToken,
			RefreshToken: tokens.RefreshToken,
			ExpiresAt:    tokens.ExpiresAt,
		}
		return nil
	})
	if err != nil {
		return contracts.AuthTokens{}, err
	}
	if refErr != nil {
		return contracts.AuthTokens{}, contracts.ErrUnauthorized
	}
	return out, nil
}

// LogoutSession revokes the given browser session and audits logout.
func (s *Service) LogoutSession(ctx context.Context, sessionID string) error {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}
	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return err
	}
	return s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		sess, err := s.stack.IdentityStore.GetSession(work, foundation.HostTenantID, sessionID)
		if err != nil {
			if errors.Is(err, modid.ErrNotFound) {
				return nil
			}
			return err
		}
		if err := s.stack.Identity.RevokeSession(work, foundation.HostTenantID, sess.AccountID, sessionID); err != nil && !errors.Is(err, modid.ErrNotFound) {
			return err
		}
		return s.recordAuditInUOW(work, sess.AccountID, "", "console_logout", map[string]any{
			"session_id": sessionID,
		})
	})
}

// LogoutByRefreshToken revokes the session and refresh family identified by an
// opaque refresh cookie token when the caller invokes logout without a Bearer JWT.
func (s *Service) LogoutByRefreshToken(ctx context.Context, refreshToken string) error {
	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		return nil
	}
	sum := sha256.Sum256([]byte(refreshToken))
	tokenHash := hex.EncodeToString(sum[:])
	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return err
	}
	return s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		rt, err := s.stack.IdentityStore.GetRefreshTokenByHash(work, tokenHash)
		if err != nil {
			if errors.Is(err, modid.ErrNotFound) {
				return nil
			}
			return err
		}
		_ = s.stack.IdentityStore.RevokeRefreshFamily(work, rt.FamilyID)
		if err := s.stack.Identity.RevokeSession(work, foundation.HostTenantID, rt.AccountID, rt.SessionID); err != nil && !errors.Is(err, modid.ErrNotFound) {
			return err
		}
		return s.recordAuditInUOW(work, rt.AccountID, "", "console_logout", map[string]any{
			"session_id": rt.SessionID,
		})
	})
}

// VerifyAccessToken validates a short-lived KeyRing access JWT against live
// account state, revision, session, and idle timeout.
func (s *Service) VerifyAccessToken(ctx context.Context, token string) (contracts.Account, string, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return contracts.Account{}, "", contracts.ErrUnauthorized
	}
	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return contracts.Account{}, "", err
	}
	var out contracts.Account
	var sessionID string
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		claims, err := s.stack.Identity.AccessTokenVerifier().ParseAndVerify(work, token)
		if err != nil {
			return contracts.ErrUnauthorized
		}
		acc, err := s.stack.IdentityStore.GetAccount(work, foundation.HostTenantID, claims.Subject)
		if err != nil {
			return contracts.ErrUnauthorized
		}
		if acc.State != modid.StateActive {
			return contracts.ErrUnauthorized
		}
		sessionID = claims.SessionID
		out, err = s.mapAccountWithRoles(work, acc)
		return err
	})
	return out, sessionID, err
}

// VerifySessionToken validates a stateful browser session cookie token.
func (s *Service) VerifySessionToken(ctx context.Context, token string) (contracts.Account, string, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return contracts.Account{}, "", contracts.ErrUnauthorized
	}
	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return contracts.Account{}, "", err
	}
	var out contracts.Account
	var sessionID string
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		sess, acc, err := s.stack.Identity.VerifySession(work, token)
		if err != nil {
			return contracts.ErrUnauthorized
		}
		if acc.State != modid.StateActive {
			return contracts.ErrUnauthorized
		}
		sessionID = sess.ID
		out, err = s.mapAccountWithRoles(work, acc)
		return err
	})
	return out, sessionID, err
}

// ListMySessions lists browser sessions belonging to principalID.
func (s *Service) ListMySessions(ctx context.Context, principalID string) ([]contracts.SessionInfo, error) {
	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return nil, err
	}
	var out []contracts.SessionInfo
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		list, err := s.stack.IdentityStore.ListSessions(work, foundation.HostTenantID, principalID)
		if err != nil {
			return err
		}
		out = make([]contracts.SessionInfo, 0, len(list))
		for _, sess := range list {
			out = append(out, contracts.SessionInfo{
				ID:         sess.ID,
				AccountID:  sess.AccountID,
				ClientIP:   sess.ClientIP,
				UserAgent:  sess.UserAgent,
				Revoked:    sess.Revoked,
				ExpiresAt:  sess.ExpiresAt,
				CreatedAt:  sess.CreatedAt,
				LastSeenAt: sess.LastSeenAt,
			})
		}
		return nil
	})
	return out, err
}

// RevokeSession revokes one browser session owned by targetPrincipalID.
func (s *Service) RevokeSession(ctx context.Context, actorID, targetPrincipalID, sessionID string) error {
	var actorCtx context.Context
	var err error
	if actorID == targetPrincipalID {
		actorCtx, err = s.bindActor(ctx, actorID)
	} else {
		actorCtx, err = s.requirePerm(ctx, actorID, foundation.PermUsersSuspend)
	}
	if err != nil {
		return err
	}
	return s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		sess, err := s.stack.IdentityStore.GetSession(work, foundation.HostTenantID, sessionID)
		if err != nil {
			if errors.Is(err, modid.ErrNotFound) {
				return contracts.ErrNotFound
			}
			return err
		}
		if sess.AccountID != targetPrincipalID {
			return contracts.ErrNotFound
		}
		if err := s.stack.Identity.RevokeSession(work, foundation.HostTenantID, targetPrincipalID, sessionID); err != nil {
			return err
		}
		return s.recordAuditInUOW(work, targetPrincipalID, "", "console_session_revoked", map[string]any{
			"actor_id":   actorID,
			"session_id": sessionID,
		})
	})
}

// GetAccount loads one account with its current roles and effective permissions.
func (s *Service) GetAccount(ctx context.Context, accountID string) (contracts.Account, error) {
	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return contracts.Account{}, err
	}
	var out contracts.Account
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		acc, err := s.stack.IdentityStore.GetAccount(work, foundation.HostTenantID, accountID)
		if err != nil {
			if errors.Is(err, modid.ErrNotFound) {
				return contracts.ErrNotFound
			}
			return err
		}
		out, err = s.mapAccountWithRoles(work, acc)
		return err
	})
	return out, err
}

// ListAccounts returns accounts filtered optionally by status.
func (s *Service) ListAccounts(ctx context.Context, status contracts.AccountStatus) ([]contracts.Account, error) {
	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return nil, err
	}
	var state modid.AccountState
	if status != "" {
		state = modid.AccountState(domain.MapStatusToState(status))
	}
	var out []contracts.Account
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		list, err := s.stack.IdentityStore.ListAccounts(work, foundation.HostTenantID, state)
		if err != nil {
			return err
		}
		out = make([]contracts.Account, 0, len(list))
		for _, acc := range list {
			mapped, err := s.mapAccountWithRoles(work, acc)
			if err != nil {
				return err
			}
			out = append(out, mapped)
		}
		return nil
	})
	return out, err
}

// CreateAccount creates a local user account on behalf of an authorized administrator.
func (s *Service) CreateAccount(ctx context.Context, actorID string, req contracts.CreateAccountRequest) (contracts.Account, error) {
	actorCtx, err := s.requirePerm(ctx, actorID, foundation.PermUsersCreate)
	if err != nil {
		return contracts.Account{}, err
	}
	req.Username = strings.TrimSpace(req.Username)
	req.Email = strings.TrimSpace(req.Email)
	req.DisplayName = strings.TrimSpace(req.DisplayName)
	if req.Username == "" {
		return contracts.Account{}, fmt.Errorf("%w: username is required", contracts.ErrInvalid)
	}
	if err := domain.ValidatePassword(req.Password); err != nil {
		return contracts.Account{}, err
	}
	initialState := modid.StateActive
	if req.Status != "" {
		initialState = modid.AccountState(domain.MapStatusToState(req.Status))
	}
	if req.DisplayName == "" {
		req.DisplayName = req.Username
	}
	rolesToGrant := req.Roles
	if len(rolesToGrant) == 0 {
		rolesToGrant = []string{foundation.RoleUser}
	}
	for _, r := range rolesToGrant {
		if !strings.EqualFold(strings.TrimSpace(r), foundation.RoleUser) {
			if _, err := s.requirePerm(ctx, actorID, foundation.PermRolesAssign); err != nil {
				return contracts.Account{}, err
			}
			break
		}
	}

	var out contracts.Account
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		acc, err := s.stack.Identity.Register(work, modid.RegisterRequest{
			TenantID:     foundation.HostTenantID,
			Username:     req.Username,
			Email:        req.Email,
			DisplayName:  req.DisplayName,
			Password:     req.Password,
			InitialState: initialState,
		})
		if err != nil {
			return mapIdentityErr(err)
		}
		for _, roleName := range rolesToGrant {
			roleObj, err := s.stack.PolicyStore.GetRoleByName(work, foundation.HostScopeRef, strings.TrimSpace(roleName))
			if err != nil {
				return mapPolicyErr(err)
			}
			if err := s.stack.PolicyStore.AssignRole(work, policy.RoleAssignment{
				Scope:     foundation.HostScopeRef,
				Principal: scope.PrincipalRef{Kind: "user", ID: acc.ID},
				RoleID:    roleObj.ID,
			}); err != nil {
				return err
			}
			if err := s.meta.SetRoleGrantSource(work, acc.ID, roleObj.ID, contracts.GrantSourceManual, s.now()); err != nil {
				return err
			}
		}
		if err := s.recordAuditInUOW(work, acc.ID, "", "principal_created", map[string]any{
			"actor_id": actorID,
			"username": acc.Username,
		}); err != nil {
			return err
		}
		out, err = s.mapAccountWithRoles(work, acc)
		return err
	})
	return out, err
}

// UpdateOwnProfile updates the caller's own display name and optional email.
func (s *Service) UpdateOwnProfile(ctx context.Context, actorID, displayName string, email *string) (contracts.Account, error) {
	actorCtx, err := s.bindActor(ctx, actorID)
	if err != nil {
		return contracts.Account{}, err
	}
	var out contracts.Account
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		acc, err := s.stack.Identity.UpdateProfile(work, foundation.HostTenantID, actorID, displayName, email)
		if err != nil {
			return mapIdentityErr(err)
		}
		if err := s.recordAuditInUOW(work, actorID, "", "principal_modified", map[string]any{
			"actor_id": actorID,
		}); err != nil {
			return err
		}
		out, err = s.mapAccountWithRoles(work, acc)
		return err
	})
	return out, err
}

// UpdateAccount updates another user's display name and optional email (requires users:write).
func (s *Service) UpdateAccount(ctx context.Context, actorID, targetID, displayName string, email *string) (contracts.Account, error) {
	actorCtx, err := s.requirePerm(ctx, actorID, foundation.PermUsersWrite)
	if err != nil {
		return contracts.Account{}, err
	}
	var out contracts.Account
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		acc, err := s.stack.Identity.AdminUpdateAccount(work, s.stack.Authorizer, targetID, displayName, email)
		if err != nil {
			return mapIdentityErr(err)
		}
		if err := s.recordAuditInUOW(work, targetID, "", "principal_modified", map[string]any{
			"actor_id": actorID,
		}); err != nil {
			return err
		}
		out, err = s.mapAccountWithRoles(work, acc)
		return err
	})
	return out, err
}

// ChangePassword updates the caller's password and revokes all sessions other than keepSessionID.
// Returns the number of other active sessions revoked.
func (s *Service) ChangePassword(ctx context.Context, actorID, oldPassword, newPassword, keepSessionID, clientIP string) (int, error) {
	if err := domain.ValidatePassword(newPassword); err != nil {
		return 0, err
	}
	actorCtx, err := s.bindActor(ctx, actorID)
	if err != nil {
		return 0, err
	}
	throttleKey := actorID
	_ = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		if acc, aerr := s.stack.IdentityStore.GetAccount(work, foundation.HostTenantID, actorID); aerr == nil && acc.Username != "" {
			throttleKey = acc.Username
		}
		return nil
	})
	sourceKey := strings.TrimSpace(clientIP)
	if sourceKey == "" {
		sourceKey = "unknown"
	}
	if s.stack.LoginThrottler != nil {
		dec, err := s.stack.LoginThrottler.Reserve(ctx, foundation.HostTenantID, throttleKey, sourceKey)
		if err != nil {
			return 0, mapThrottleErr(err)
		}
		if !dec.Allowed {
			return 0, &contracts.ThrottledError{
				RetryAfter: dec.RetryAfter,
				Dimension:  dec.Dimension,
			}
		}
	}
	var revoked int
	var changeErr error
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		sessions, _ := s.stack.IdentityStore.ListSessions(work, foundation.HostTenantID, actorID)
		now := s.now()
		for _, sess := range sessions {
			if !sess.Revoked && sess.ExpiresAt.After(now) && sess.ID != keepSessionID {
				revoked++
			}
		}
		if _, err := s.stack.Identity.ChangePassword(work, foundation.HostTenantID, actorID, oldPassword, newPassword, keepSessionID, clientIP); err != nil {
			if errors.Is(err, modid.ErrInvalidCredentials) {
				changeErr = contracts.ErrUnauthorized
				_ = s.recordAuditInUOW(work, actorID, "", "password_change_failure", map[string]any{
					"actor_id":  actorID,
					"client_ip": clientIP,
				})
				return nil
			}
			return mapIdentityErr(err)
		}
		return s.recordAuditInUOW(work, actorID, "", "principal_modified", map[string]any{
			"actor_id": actorID,
			"action":   "password_changed",
		})
	})
	if err != nil {
		return 0, err
	}
	if changeErr != nil {
		return 0, changeErr
	}
	if s.stack.LoginThrottler != nil {
		_ = s.stack.LoginThrottler.RecordSuccess(ctx, foundation.HostTenantID, throttleKey, sourceKey)
	}
	return revoked, nil
}

// AdminResetPassword resets a target account's password and revokes all its sessions.
func (s *Service) AdminResetPassword(ctx context.Context, actorID, targetID, newPassword string) error {
	if err := domain.ValidatePassword(newPassword); err != nil {
		return err
	}
	actorCtx, err := s.requirePerm(ctx, actorID, foundation.PermUsersWrite)
	if err != nil {
		return err
	}
	return s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		if _, err := s.stack.Identity.ResetPassword(work, s.stack.Authorizer, targetID, newPassword); err != nil {
			return mapIdentityErr(err)
		}
		return s.recordAuditInUOW(work, targetID, "", "admin_action", map[string]any{
			"actor_id": actorID,
			"action":   "password_reset",
		})
	})
}

// ApproveAccount approves a pending_approval account (requires users:approve).
func (s *Service) ApproveAccount(ctx context.Context, actorID, targetID string) (contracts.Account, error) {
	actorCtx, err := s.requirePerm(ctx, actorID, foundation.PermUsersApprove)
	if err != nil {
		return contracts.Account{}, err
	}
	var out contracts.Account
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		acc, err := s.stack.Identity.ApproveAccount(work, allowPermAuthorizer{base: s.stack.Authorizer, granted: foundation.PermUsersWrite}, targetID)
		if err != nil {
			return mapIdentityErr(err)
		}
		// Ensure newly approved users have the built-in user role if they hold no roles yet.
		existingRoles, err := s.stack.PolicyStore.PrincipalRoleIDs(work, foundation.HostScopeRef, scope.PrincipalRef{Kind: "user", ID: acc.ID})
		if err != nil {
			return err
		}
		if len(existingRoles) == 0 {
			if err := s.stack.PolicyStore.AssignRole(work, policy.RoleAssignment{
				Scope:     foundation.HostScopeRef,
				Principal: scope.PrincipalRef{Kind: "user", ID: acc.ID},
				RoleID:    foundation.RoleUser,
			}); err != nil {
				return err
			}
			if err := s.meta.SetRoleGrantSource(work, acc.ID, foundation.RoleUser, contracts.GrantSourceManual, s.now()); err != nil {
				return err
			}
		}
		if err := s.recordAuditInUOW(work, targetID, "", "user_approved", map[string]any{
			"actor_id": actorID,
		}); err != nil {
			return err
		}
		out, err = s.mapAccountWithRoles(work, acc)
		return err
	})
	return out, err
}

// RejectAccount rejects and removes a pending_approval account (requires users:approve).
func (s *Service) RejectAccount(ctx context.Context, actorID, targetID string) (contracts.Account, error) {
	actorCtx, err := s.requirePerm(ctx, actorID, foundation.PermUsersApprove)
	if err != nil {
		return contracts.Account{}, err
	}
	var out contracts.Account
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		acc, err := s.stack.IdentityStore.GetAccount(work, foundation.HostTenantID, targetID)
		if err != nil {
			return mapIdentityErr(err)
		}
		if acc.State != modid.StatePending {
			return fmt.Errorf("%w: account is not pending approval", contracts.ErrInvalid)
		}
		out, err = s.mapAccountWithRoles(work, acc)
		if err != nil {
			return err
		}
		out.Status = contracts.StatusRejected

		pRef := scope.PrincipalRef{Kind: "user", ID: targetID}
		roleIDs, err := s.stack.PolicyStore.PrincipalRoleIDs(work, foundation.HostScopeRef, pRef)
		if err != nil {
			return err
		}
		for _, rid := range roleIDs {
			if err := s.stack.PolicyStore.UnassignRole(work, foundation.HostScopeRef, pRef, rid); err != nil {
				return err
			}
		}
		if err := s.meta.DeletePrincipalGrantSources(work, targetID); err != nil {
			return err
		}
		userGrants, err := s.stack.PolicyStore.ListGrants(work, foundation.HostScopeRef, policy.ProviderUser, policy.PrincipalKey(pRef))
		if err != nil {
			return err
		}
		for _, g := range userGrants {
			if err := s.stack.PolicyStore.SetGrant(work, policy.Grant{
				Scope:       foundation.HostScopeRef,
				Provider:    policy.ProviderUser,
				ProviderKey: policy.PrincipalKey(pRef),
				Permission:  g.Permission,
				Decision:    policy.Abstain,
			}); err != nil {
				return err
			}
		}
		links, err := s.stack.OIDCStore.ListAccountLinks(work, foundation.HostTenantID, targetID)
		if err != nil {
			return err
		}
		for _, l := range links {
			if err := s.stack.OIDCStore.DeleteLink(work, foundation.HostTenantID, l.ProviderID, l.ExternalSubject); err != nil {
				return err
			}
		}
		if err := s.meta.DeleteAccountExternalIdentities(work, targetID); err != nil {
			return err
		}
		if err := s.stack.Identity.DeleteAccount(work, allowPermAuthorizer{base: s.stack.Authorizer, granted: foundation.PermUsersWrite}, targetID); err != nil {
			return mapIdentityErr(err)
		}
		return s.recordAuditInUOW(work, targetID, "", "user_rejected", map[string]any{
			"actor_id":     actorID,
			"display_name": acc.DisplayName,
		})
	})
	return out, err
}

func (s *Service) checkLastAdminRemovalInUOW(work context.Context, targetID string) error {
	for _, perm := range []string{foundation.PermRolesAssign, foundation.PermRolesPermissionsWrite} {
		holders, err := s.activeHoldersOfPerm(work, perm)
		if err != nil {
			return err
		}
		if len(holders) > 0 && domain.RemainingActiveHolders(holders, targetID) == 0 {
			return contracts.ErrLastAdmin
		}
	}
	return nil
}

// SuspendAccount suspends targetID (enforcing CN-024 last-admin guard), revokes
// all its sessions, and publishes PrincipalSuspendedEvent to kick live channels.
func (s *Service) SuspendAccount(ctx context.Context, actorID, targetID, reason string) (contracts.Account, error) {
	actorCtx, err := s.requirePerm(ctx, actorID, foundation.PermUsersSuspend)
	if err != nil {
		return contracts.Account{}, err
	}
	var out contracts.Account
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		if err := s.checkLastAdminRemovalInUOW(work, targetID); err != nil {
			return err
		}
		acc, err := s.stack.Identity.SuspendAccount(work, allowPermAuthorizer{base: s.stack.Authorizer, granted: foundation.PermUsersWrite}, targetID, strings.TrimSpace(reason))
		if err != nil {
			return mapIdentityErr(err)
		}
		if err := s.recordAuditInUOW(work, targetID, "", "principal_suspended", map[string]any{
			"actor_id": actorID,
			"reason":   strings.TrimSpace(reason),
		}); err != nil {
			return err
		}
		out, err = s.mapAccountWithRoles(work, acc)
		return err
	})
	if err != nil {
		return contracts.Account{}, err
	}
	foundation.Publish(s.stack.Events, ctx, contracts.PrincipalSuspendedEvent{PrincipalID: targetID})
	return out, nil
}

// ResumeAccount reactivates a suspended account (requires users:suspend).
func (s *Service) ResumeAccount(ctx context.Context, actorID, targetID string) (contracts.Account, error) {
	actorCtx, err := s.requirePerm(ctx, actorID, foundation.PermUsersSuspend)
	if err != nil {
		return contracts.Account{}, err
	}
	var out contracts.Account
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		acc, err := s.stack.Identity.ActivateAccount(work, allowPermAuthorizer{base: s.stack.Authorizer, granted: foundation.PermUsersWrite}, targetID)
		if err != nil {
			return mapIdentityErr(err)
		}
		if err := s.recordAuditInUOW(work, targetID, "", "principal_resumed", map[string]any{
			"actor_id": actorID,
		}); err != nil {
			return err
		}
		out, err = s.mapAccountWithRoles(work, acc)
		return err
	})
	return out, err
}

// DeleteAccount permanently removes targetID (enforcing CN-024 last-admin guard),
// revokes its credentials, cleans up OIDC links & RBAC assignments inside the
// same UOW transaction, preserves audit history (AUD-012), and publishes
// PrincipalDeletedEvent for exposure/remote cleanup.
func (s *Service) DeleteAccount(ctx context.Context, actorID, targetID string) error {
	actorCtx, err := s.requirePerm(ctx, actorID, foundation.PermUsersDelete)
	if err != nil {
		return err
	}
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		if err := s.checkLastAdminRemovalInUOW(work, targetID); err != nil {
			return err
		}

		pRef := scope.PrincipalRef{Kind: "user", ID: targetID}

		// Clean up role assignments and direct user permission grants.
		roleIDs, err := s.stack.PolicyStore.PrincipalRoleIDs(work, foundation.HostScopeRef, pRef)
		if err != nil {
			return err
		}
		for _, rid := range roleIDs {
			if err := s.stack.PolicyStore.UnassignRole(work, foundation.HostScopeRef, pRef, rid); err != nil {
				return err
			}
		}
		if err := s.meta.DeletePrincipalGrantSources(work, targetID); err != nil {
			return err
		}
		userGrants, err := s.stack.PolicyStore.ListGrants(work, foundation.HostScopeRef, policy.ProviderUser, policy.PrincipalKey(pRef))
		if err != nil {
			return err
		}
		for _, g := range userGrants {
			if err := s.stack.PolicyStore.SetGrant(work, policy.Grant{
				Scope:       foundation.HostScopeRef,
				Provider:    policy.ProviderUser,
				ProviderKey: policy.PrincipalKey(pRef),
				Permission:  g.Permission,
				Decision:    policy.Abstain,
			}); err != nil {
				return err
			}
		}

		// Clean up OIDC external links.
		links, err := s.stack.OIDCStore.ListAccountLinks(work, foundation.HostTenantID, targetID)
		if err != nil {
			return err
		}
		for _, l := range links {
			if err := s.stack.OIDCStore.DeleteLink(work, foundation.HostTenantID, l.ProviderID, l.ExternalSubject); err != nil {
				return err
			}
		}
		if err := s.meta.DeleteAccountExternalIdentities(work, targetID); err != nil {
			return err
		}

		// Revoke device keys and API keys so deleted principals cannot authenticate.
		dKeys, err := s.stack.PubKeyStore.ListKeys(work, foundation.HostScopeRef, pRef)
		if err != nil {
			return err
		}
		for _, dk := range dKeys {
			if !dk.Revoked {
				if err := s.stack.PubKeyStore.RevokeKeyWithReason(work, foundation.HostScopeRef, dk.ID, "account deleted", s.now()); err != nil {
					return err
				}
			}
		}
		aKeys, err := s.stack.APIKeyStore.ListByCreator(work, foundation.HostScopeRef, pRef)
		if err != nil {
			return err
		}
		for _, ak := range aKeys {
			if ak.RevokedAt == nil {
				if err := s.stack.APIKeyStore.RevokeWithReason(work, foundation.HostScopeRef, ak.ID, "account deleted", s.now()); err != nil {
					return err
				}
			}
		}

		// Hard delete account row (sessions, refresh tokens, recovery codes cascade).
		if err := s.stack.Identity.DeleteAccount(work, allowPermAuthorizer{base: s.stack.Authorizer, granted: foundation.PermUsersWrite}, targetID); err != nil {
			return mapIdentityErr(err)
		}
		return s.recordAuditInUOW(work, targetID, "", "principal_deleted", map[string]any{
			"actor_id": actorID,
		})
	})
	if err != nil {
		return err
	}
	foundation.Publish(s.stack.Events, ctx, contracts.PrincipalDeletedEvent{PrincipalID: targetID})
	return nil
}

// AccountCredentialCounts returns total and revoked device-key and API-key
// counts for targetID without requiring devicekeys:read.any or apikeys:read.any
// (requires users:read).
func (s *Service) AccountCredentialCounts(ctx context.Context, actorID, targetID string) (devices, revokedDevices, apiKeys, revokedAPIKeys int, err error) {
	actorCtx, err := s.requirePerm(ctx, actorID, foundation.PermUsersRead)
	if err != nil {
		return 0, 0, 0, 0, err
	}
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		if _, err := s.stack.IdentityStore.GetAccount(work, foundation.HostTenantID, targetID); err != nil {
			return mapIdentityErr(err)
		}
		pRef := scope.PrincipalRef{Kind: "user", ID: targetID}
		dks, err := s.stack.PubKeyStore.ListKeys(work, foundation.HostScopeRef, pRef)
		if err != nil {
			return err
		}
		devices = len(dks)
		for _, k := range dks {
			if k.Revoked {
				revokedDevices++
			}
		}
		aks, err := s.stack.APIKeyStore.ListByCreator(work, foundation.HostScopeRef, pRef)
		if err != nil {
			return err
		}
		apiKeys = len(aks)
		for _, k := range aks {
			if k.RevokedAt != nil {
				revokedAPIKeys++
			}
		}
		return nil
	})
	if err != nil {
		return 0, 0, 0, 0, err
	}
	return devices, revokedDevices, apiKeys, revokedAPIKeys, nil
}

func mapIdentityErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, modid.ErrNotFound):
		return contracts.ErrNotFound
	case errors.Is(err, modid.ErrConflict):
		return contracts.ErrConflict
	case errors.Is(err, modid.ErrInvalid):
		return fmt.Errorf("%w: %v", contracts.ErrInvalid, err)
	case errors.Is(err, modid.ErrInvalidCredentials):
		return contracts.ErrUnauthorized
	case errors.Is(err, modid.ErrAccountPending):
		return contracts.ErrAccountPending
	case errors.Is(err, modid.ErrAccountSuspended):
		return contracts.ErrAccountSuspended
	case errors.Is(err, scope.ErrDenied):
		return contracts.ErrForbidden
	default:
		return err
	}
}
