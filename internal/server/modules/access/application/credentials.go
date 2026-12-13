package application

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/modules/pubkeyauth"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/ratelimit"
	"github.com/pangolin-framework/pangolin/security/scope"

	"github.com/developers-homelab/qalum/internal/server/foundation"
	"github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	"github.com/developers-homelab/qalum/internal/server/modules/access/domain"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// StartDeviceEnrollment initiates an out-of-band Ed25519 device key registration.
func (s *Service) StartDeviceEnrollment(ctx context.Context, req contracts.StartDeviceEnrollmentRequest) (contracts.DeviceEnrollment, error) {
	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return contracts.DeviceEnrollment{}, err
	}
	var out contracts.DeviceEnrollment
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		e, err := s.stack.PubKey.StartEnrollment(work, pubkeyauth.StartEnrollmentRequest{
			TenantID:              foundation.HostTenantID,
			PublicKey:             req.PublicKey,
			Hostname:              req.Hostname,
			Label:                 req.Label,
			RegisteredFrom:        req.RegisteredFrom,
			RegisteredFromTrusted: req.RegisteredFromTrusted,
		})
		if err != nil {
			return mapPubKeyErr(err)
		}
		out = mapDeviceEnrollment(e)
		return nil
	})
	return out, err
}

// PollDeviceEnrollment returns the non-secret enrollment status for CLI/desktop polling.
func (s *Service) PollDeviceEnrollment(ctx context.Context, handle string) (contracts.DeviceEnrollment, error) {
	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return contracts.DeviceEnrollment{}, err
	}
	var out contracts.DeviceEnrollment
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		e, err := s.stack.PubKey.PollEnrollment(work, handle)
		if err != nil {
			return mapPubKeyErr(err)
		}
		out = mapDeviceEnrollment(e)
		return nil
	})
	return out, err
}

// GetDeviceEnrollmentForViewer returns enrollment metadata for an authenticated browser viewer.
func (s *Service) GetDeviceEnrollmentForViewer(ctx context.Context, viewerID, handle string) (contracts.DeviceEnrollment, error) {
	actorCtx, err := s.bindActor(ctx, viewerID)
	if err != nil {
		return contracts.DeviceEnrollment{}, err
	}
	var out contracts.DeviceEnrollment
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		e, err := s.stack.PubKey.GetEnrollmentForViewer(work, handle)
		if err != nil {
			return mapPubKeyErr(err)
		}
		out = mapDeviceEnrollment(e)
		return nil
	})
	return out, err
}

// ApproveDeviceEnrollment approves a pending device key enrollment on behalf of actorID
// (requires devicekeys:create), consulting per-user identity.deviceLoginConfirmation (AUTH-026).
func (s *Service) ApproveDeviceEnrollment(ctx context.Context, actorID, handle, labelOverride string) (contracts.DeviceApprovalResult, error) {
	actorCtx, err := s.requirePerm(ctx, actorID, foundation.PermDeviceKeysCreate)
	if err != nil {
		return contracts.DeviceApprovalResult{}, err
	}
	requireConfirm, err := s.settings.DeviceLoginConfirmationRequired(ctx, actorID)
	if err != nil {
		return contracts.DeviceApprovalResult{}, err
	}
	var out contracts.DeviceApprovalResult
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		enr, err := s.stack.PubKeyStore.GetEnrollment(work, handle)
		if err != nil {
			return mapPubKeyErr(err)
		}
		if enr.TenantID != foundation.HostTenantID || !enr.ExpiresAt.After(s.now()) {
			return contracts.ErrNotFound
		}
		if enr.Status != pubkeyauth.StatusPending {
			return fmt.Errorf("%w: enrollment is already %s", contracts.ErrConflict, enr.Status)
		}
		res, err := s.stack.PubKey.ApproveEnrollment(work, nil, pubkeyauth.ApproveEnrollmentRequest{
			Handle:             handle,
			RequireConfirmCode: requireConfirm,
			LabelOverride:      labelOverride,
		})
		if err != nil {
			return mapPubKeyErr(err)
		}
		out = contracts.DeviceApprovalResult{
			Handle:      res.Handle,
			Status:      res.Status,
			ConfirmCode: res.ConfirmCode,
			ExpiresAt:   res.ExpiresAt,
		}
		if res.Key != nil {
			dk := mapDeviceKey(*res.Key)
			out.Key = &dk
			if err := s.recordAuditInUOW(work, actorID, dk.ID, "credential_issued", map[string]any{
				"actor_id": actorID,
				"kind":     "device_key",
				"hostname": dk.Hostname,
				"label":    dk.Label,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// ConfirmDeviceEnrollment completes RFC 10027 confirmation-code verification and activates the key.
func (s *Service) ConfirmDeviceEnrollment(ctx context.Context, handle, code string) (contracts.DeviceConfirmResult, error) {
	handle = strings.TrimSpace(handle)
	code = strings.TrimSpace(code)
	if handle == "" || code == "" {
		return contracts.DeviceConfirmResult{}, fmt.Errorf("%w: handle and code are required", contracts.ErrInvalid)
	}
	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return contracts.DeviceConfirmResult{}, err
	}
	var out contracts.DeviceConfirmResult
	var confirmErr error
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		enr, err := s.stack.PubKeyStore.GetEnrollment(work, handle)
		if err != nil {
			confirmErr = err
			return nil
		}
		if enr.TenantID != foundation.HostTenantID || !enr.ExpiresAt.After(s.now()) {
			confirmErr = pubkeyauth.ErrNotFound
			return nil
		}
		if enr.Status != pubkeyauth.StatusAwaitingConfirmation {
			confirmErr = fmt.Errorf("%w: enrollment is %s", contracts.ErrConflict, enr.Status)
			return nil
		}
		res, err := s.stack.PubKey.ConfirmEnrollment(work, handle, code)
		if err != nil {
			confirmErr = err
			var codeErr *pubkeyauth.InvalidCodeError
			if errors.As(err, &codeErr) && codeErr.AttemptsLeft == 0 {
				_ = s.recordAuditInUOW(work, "", "", "device_key_confirmation_exhausted", map[string]any{
					"handle": handle,
				})
			}
			// Keep failed attempt increment committed!
			return nil
		}
		dk := mapDeviceKey(res.Key)
		out = contracts.DeviceConfirmResult{
			Status: res.Status,
			KeyID:  res.KeyID,
			Key:    dk,
		}
		return s.recordAuditInUOW(work, dk.PrincipalID, dk.ID, "credential_issued", map[string]any{
			"actor_id": dk.PrincipalID,
			"kind":     "device_key",
			"hostname": dk.Hostname,
			"label":    dk.Label,
		})
	})
	if err != nil {
		return contracts.DeviceConfirmResult{}, err
	}
	if confirmErr != nil {
		var codeErr *pubkeyauth.InvalidCodeError
		if errors.As(confirmErr, &codeErr) {
			return contracts.DeviceConfirmResult{}, &contracts.InvalidConfirmCodeError{
				AttemptsLeft: codeErr.AttemptsLeft,
			}
		}
		return contracts.DeviceConfirmResult{}, mapPubKeyErr(confirmErr)
	}
	return out, nil
}

// RejectDeviceEnrollment rejects a pending or awaiting_confirmation enrollment.
func (s *Service) RejectDeviceEnrollment(ctx context.Context, actorID, handle string) error {
	actorCtx, err := s.bindActor(ctx, actorID)
	if err != nil {
		return err
	}
	return s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		enr, err := s.stack.PubKeyStore.GetEnrollment(work, handle)
		if err != nil {
			return mapPubKeyErr(err)
		}
		if enr.TenantID != foundation.HostTenantID || !enr.ExpiresAt.After(s.now()) {
			return contracts.ErrNotFound
		}
		switch enr.Status {
		case pubkeyauth.StatusPending:
		case pubkeyauth.StatusAwaitingConfirmation:
			if enr.ApprovedOwner != nil && enr.ApprovedOwner.ID != actorID {
				return contracts.ErrForbidden
			}
		default:
			return fmt.Errorf("%w: enrollment is already %s", contracts.ErrConflict, enr.Status)
		}
		if err := s.stack.PubKey.RejectEnrollment(work, nil, handle); err != nil {
			return mapPubKeyErr(err)
		}
		return nil
	})
}

// ImportDeviceKey manually imports an Ed25519 public key for actorID (requires devicekeys:create).
func (s *Service) ImportDeviceKey(ctx context.Context, actorID string, req contracts.ImportDeviceKeyRequest) (contracts.DeviceKey, error) {
	actorCtx, err := s.requirePerm(ctx, actorID, foundation.PermDeviceKeysCreate)
	if err != nil {
		return contracts.DeviceKey{}, err
	}
	var out contracts.DeviceKey
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		key, err := s.stack.PubKey.ImportKey(work, nil, pubkeyauth.ImportKeyRequest{
			PublicKey:             req.PublicKey,
			Hostname:              req.Hostname,
			Label:                 req.Label,
			RegisteredFrom:        req.RegisteredFrom,
			RegisteredFromTrusted: req.RegisteredFromTrusted,
		})
		if err != nil {
			return mapPubKeyErr(err)
		}
		out = mapDeviceKey(key)
		return s.recordAuditInUOW(work, actorID, out.ID, "credential_issued", map[string]any{
			"actor_id": actorID,
			"kind":     "device_key",
			"source":   "manual_import",
			"hostname": out.Hostname,
			"label":    out.Label,
		})
	})
	return out, err
}

// IssueDeviceChallenge issues a single-use 32-byte server challenge for keyID.
func (s *Service) IssueDeviceChallenge(ctx context.Context, keyID string) (contracts.DeviceChallenge, error) {
	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return contracts.DeviceChallenge{}, err
	}
	var out contracts.DeviceChallenge
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		ch, err := s.stack.PubKey.IssueChallenge(work, keyID)
		if err != nil {
			return mapPubKeyErr(err)
		}
		out = contracts.DeviceChallenge{
			Challenge:        ch.Challenge,
			ExpiresInSeconds: ch.ExpiresInSeconds,
			ExpiresAt:        ch.ExpiresAt,
		}
		return nil
	})
	return out, err
}

// GetDeviceKey loads one device key by ID for internal cross-module verification (e.g. Remote RM-010/013/020).
func (s *Service) GetDeviceKey(ctx context.Context, keyID string) (contracts.DeviceKey, error) {
	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return contracts.DeviceKey{}, err
	}
	var out contracts.DeviceKey
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		k, err := s.stack.PubKeyStore.GetKey(work, strings.TrimSpace(keyID))
		if err != nil {
			return mapPubKeyErr(err)
		}
		out = mapDeviceKey(k)
		return nil
	})
	return out, err
}

// ListDeviceKeys lists device keys for ownerID (or all keys if ownerID == "" and caller holds devicekeys:read.any).
func (s *Service) ListDeviceKeys(ctx context.Context, actorID, ownerID string) ([]contracts.DeviceKey, error) {
	var actorCtx context.Context
	var err error
	if strings.TrimSpace(ownerID) == "" {
		actorCtx, err = s.requirePerm(ctx, actorID, foundation.PermDeviceKeysReadAny)
	} else {
		actorCtx, err = s.requireAllows(ctx, actorID, foundation.PermDeviceKeysRead, ownerID)
	}
	if err != nil {
		return nil, err
	}
	var out []contracts.DeviceKey
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		var owner scope.PrincipalRef
		if strings.TrimSpace(ownerID) != "" {
			owner = scope.PrincipalRef{Kind: "user", ID: strings.TrimSpace(ownerID)}
		}
		keys, err := s.stack.PubKeyStore.ListKeys(work, foundation.HostScopeRef, owner)
		if err != nil {
			return err
		}
		out = make([]contracts.DeviceKey, 0, len(keys))
		for _, k := range keys {
			out = append(out, mapDeviceKey(k))
		}
		return nil
	})
	return out, err
}

// RevokeDeviceKey revokes keyID belonging to ownerID with reason and publishes
// KeyRevokedEvent. Returns (true, nil) when the key was already revoked.
func (s *Service) RevokeDeviceKey(ctx context.Context, actorID, ownerID, keyID, reason string) (bool, error) {
	ownerID = strings.TrimSpace(ownerID)
	keyID = strings.TrimSpace(keyID)
	var actorCtx context.Context
	var err error
	if ownerID != "" {
		actorCtx, err = s.requireAllows(ctx, actorID, foundation.PermDeviceKeysRevoke, ownerID)
	} else {
		actorCtx, err = s.bindActor(ctx, actorID)
	}
	if err != nil {
		return false, err
	}
	if keyID == "" {
		return false, contracts.ErrNotFound
	}
	var already bool
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		key, err := s.stack.PubKeyStore.GetKey(work, keyID)
		if err != nil {
			return mapPubKeyErr(err)
		}
		if ownerID != "" && key.Owner.ID != ownerID {
			return contracts.ErrNotFound
		}
		if ownerID == "" {
			eff, err := s.effectivePermMap(work, actorID)
			if err != nil {
				return err
			}
			if !foundation.Allows(eff, foundation.PermDeviceKeysRevoke, actorID, key.Owner.ID) {
				return contracts.ErrForbidden
			}
		}
		if key.Revoked {
			already = true
			return nil
		}
		if err := s.stack.PubKey.RevokeKeyWithReason(
			work,
			allowPermAuthorizer{base: s.stack.Authorizer, granted: foundation.PermDeviceKeysRevokeAny},
			keyID,
			strings.TrimSpace(reason),
		); err != nil {
			return mapPubKeyErr(err)
		}
		return s.recordAuditInUOW(work, key.Owner.ID, keyID, "credential_revoked", map[string]any{
			"actor_id": actorID,
			"kind":     "device_key",
			"reason":   strings.TrimSpace(reason),
		})
	})
	return already, err
}

// CreateAPIKey issues a new pthk_ API key bounded to tunnels:read under actorID.
func (s *Service) CreateAPIKey(ctx context.Context, actorID, name string, expiresAt *time.Time) (contracts.IssuedAPIKey, error) {
	actorCtx, err := s.requirePerm(ctx, actorID, foundation.PermAPIKeysCreate)
	if err != nil {
		return contracts.IssuedAPIKey{}, err
	}
	var out contracts.IssuedAPIKey
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		issued, err := s.stack.APIKey.Create(work, s.stack.Authorizer, apikey.CreateRequest{
			Name:        strings.TrimSpace(name),
			Permissions: []string{foundation.PermTunnelsRead},
			ExpiresAt:   expiresAt,
		})
		if err != nil {
			return mapAPIKeyErr(err)
		}
		out = contracts.IssuedAPIKey{
			Key:    mapAPIKey(issued.Key),
			Secret: issued.Secret,
		}
		return s.recordAuditInUOW(work, actorID, out.Key.ID, "credential_issued", map[string]any{
			"actor_id": actorID,
			"kind":     "api_key",
			"name":     out.Key.Name,
		})
	})
	return out, err
}

// ListAPIKeys lists API keys for ownerID (or all keys if ownerID == "" and caller holds apikeys:read.any).
func (s *Service) ListAPIKeys(ctx context.Context, actorID, ownerID string) ([]contracts.APIKey, error) {
	var actorCtx context.Context
	var err error
	if strings.TrimSpace(ownerID) == "" {
		actorCtx, err = s.requirePerm(ctx, actorID, foundation.PermAPIKeysReadAny)
	} else {
		actorCtx, err = s.requireAllows(ctx, actorID, foundation.PermAPIKeysRead, ownerID)
	}
	if err != nil {
		return nil, err
	}
	var out []contracts.APIKey
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		var keys []apikey.APIKey
		if strings.TrimSpace(ownerID) == "" {
			keys, err = s.stack.APIKeyStore.List(work, foundation.HostScopeRef)
		} else {
			keys, err = s.stack.APIKeyStore.ListByCreator(work, foundation.HostScopeRef, scope.PrincipalRef{
				Kind: "user",
				ID:   strings.TrimSpace(ownerID),
			})
		}
		if err != nil {
			return err
		}
		out = make([]contracts.APIKey, 0, len(keys))
		for _, k := range keys {
			out = append(out, mapAPIKey(k))
		}
		return nil
	})
	return out, err
}

// RevokeAPIKey revokes keyID belonging to ownerID with reason and publishes
// KeyRevokedEvent. Returns (true, nil) when the key was already revoked.
func (s *Service) RevokeAPIKey(ctx context.Context, actorID, ownerID, keyID, reason string) (bool, error) {
	ownerID = strings.TrimSpace(ownerID)
	keyID = strings.TrimSpace(keyID)
	var actorCtx context.Context
	var err error
	if ownerID != "" {
		actorCtx, err = s.requireAllows(ctx, actorID, foundation.PermAPIKeysRevoke, ownerID)
	} else {
		actorCtx, err = s.bindActor(ctx, actorID)
	}
	if err != nil {
		return false, err
	}
	if keyID == "" {
		return false, contracts.ErrNotFound
	}
	var already bool
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		key, err := s.stack.APIKeyStore.Get(work, foundation.HostScopeRef, keyID)
		if err != nil {
			return mapAPIKeyErr(err)
		}
		if ownerID != "" && key.Creator.ID != ownerID {
			return contracts.ErrNotFound
		}
		if ownerID == "" {
			eff, err := s.effectivePermMap(work, actorID)
			if err != nil {
				return err
			}
			if !foundation.Allows(eff, foundation.PermAPIKeysRevoke, actorID, key.Creator.ID) {
				return contracts.ErrForbidden
			}
		}
		if key.RevokedAt != nil {
			already = true
			return nil
		}
		if err := s.stack.APIKey.RevokeWithReason(
			work,
			allowPermAuthorizer{base: s.stack.Authorizer, granted: foundation.PermAPIKeysCreate},
			keyID,
			strings.TrimSpace(reason),
		); err != nil {
			return mapAPIKeyErr(err)
		}
		return s.recordAuditInUOW(work, key.Creator.ID, keyID, "credential_revoked", map[string]any{
			"actor_id": actorID,
			"kind":     "api_key",
			"reason":   strings.TrimSpace(reason),
		})
	})
	return already, err
}

// VerifyAPIKey implements contracts.TunnelCredentialVerifier.
// Distinguishes revoked API keys (ErrCredentialRevoked -> 403) from unknown
// tokens (ErrUnauthorized -> 401), and verifies the human creator is active.
func (s *Service) VerifyAPIKey(ctx context.Context, bearerToken string) (contracts.TunnelPrincipal, error) {
	bearerToken = strings.TrimSpace(bearerToken)
	if bearerToken == "" {
		return contracts.TunnelPrincipal{}, contracts.ErrUnauthorized
	}
	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return contracts.TunnelPrincipal{}, err
	}
	var out contracts.TunnelPrincipal
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		k, err := s.stack.APIKeyStore.FindBySecretHash(work, apikey.HashSecret(bearerToken))
		if err != nil {
			return contracts.ErrUnauthorized
		}
		if k.RevokedAt != nil {
			return contracts.ErrCredentialRevoked
		}
		now := s.now()
		if k.ExpiresAt != nil && !k.ExpiresAt.After(now) {
			return contracts.ErrCredentialRevoked
		}
		// Check previous rotated secret grace window if matched by PrevSecretHash.
		if k.SecretHash != apikey.HashSecret(bearerToken) && (k.PrevExpiresAt == nil || !k.PrevExpiresAt.After(now)) {
			return contracts.ErrUnauthorized
		}
		acc, err := s.stack.IdentityStore.GetAccount(work, foundation.HostTenantID, k.Creator.ID)
		if err != nil {
			return contracts.ErrUnauthorized
		}
		if acc.State == modid.StateSuspended {
			return contracts.ErrAccountSuspended
		}
		if acc.State != modid.StateActive {
			return contracts.ErrUnauthorized
		}
		revalidation, err := apikey.NewWorkerRevalidateRequest(k.Scope, k.ID, foundation.PermTunnelsRead, nil, nil)
		if err != nil {
			return mapAPIKeyErr(err)
		}
		if _, err := s.stack.APIKey.Revalidate(work, revalidation); err != nil {
			if errors.Is(err, apikey.ErrAuthorityUnavailable) || errors.Is(err, scope.ErrAuthorityUnavailable) {
				return contracts.ErrUnavailable
			}
			return contracts.ErrForbidden
		}
		_ = s.stack.APIKeyStore.TouchLastUsed(work, k.Scope, k.ID, now)
		out = contracts.TunnelPrincipal{
			PrincipalID:    acc.ID,
			Username:       acc.Username,
			DisplayName:    domain.DisplayNameOrFallback(acc.DisplayName, acc.Username, acc.Email, acc.ID),
			CredentialID:   k.ID,
			CredentialKind: "api_key",
		}
		return nil
	})
	return out, err
}

// VerifyDeviceKeyChallenge implements contracts.TunnelCredentialVerifier for
// Control Channel and Remote Channel WebSocket upgrades.
func (s *Service) VerifyDeviceKeyChallenge(ctx context.Context, req contracts.SignedRequest) (contracts.TunnelPrincipal, error) {
	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return contracts.TunnelPrincipal{}, err
	}
	var out contracts.TunnelPrincipal
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		// Pre-check key existence so unknown key (401) is cleanly distinguished from unknown challenge (409).
		keyRow, err := s.stack.PubKeyStore.GetKey(work, strings.TrimSpace(req.KeyID))
		if err != nil {
			if errors.Is(err, pubkeyauth.ErrNotFound) {
				return contracts.ErrUnauthorized
			}
			return err
		}
		if keyRow.Revoked {
			return contracts.ErrCredentialRevoked
		}
		key, _, err := s.stack.PubKey.VerifyChallenge(work, req.KeyID, req.Challenge, req.Signature)
		if err != nil {
			return mapVerifyPubKeyErr(err)
		}
		acc, err := s.stack.IdentityStore.GetAccount(work, foundation.HostTenantID, key.Owner.ID)
		if err != nil {
			return contracts.ErrUnauthorized
		}
		if acc.State == modid.StateSuspended {
			return contracts.ErrAccountSuspended
		}
		if acc.State != modid.StateActive {
			return contracts.ErrUnauthorized
		}
		out = contracts.TunnelPrincipal{
			PrincipalID:    acc.ID,
			Username:       acc.Username,
			DisplayName:    domain.DisplayNameOrFallback(acc.DisplayName, acc.Username, acc.Email, acc.ID),
			CredentialID:   key.ID,
			CredentialKind: "device_key",
		}
		return nil
	})
	return out, err
}

// VerifyDeviceKeyHTTPRequest implements contracts.TunnelCredentialVerifier for
// signed management HTTP requests (qalum admin *, AUTH-100).
func (s *Service) VerifyDeviceKeyHTTPRequest(ctx context.Context, req contracts.SignedRequest) (contracts.TunnelPrincipal, contracts.Account, error) {
	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return contracts.TunnelPrincipal{}, contracts.Account{}, err
	}
	var tp contracts.TunnelPrincipal
	var accView contracts.Account
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		keyRow, err := s.stack.PubKeyStore.GetKey(work, strings.TrimSpace(req.KeyID))
		if err != nil {
			if errors.Is(err, pubkeyauth.ErrNotFound) {
				return contracts.ErrUnauthorized
			}
			return err
		}
		if keyRow.Revoked {
			return contracts.ErrCredentialRevoked
		}

		// Build synthetic *http.Request for pubkeyauth.Service.VerifyHTTPRequest so
		// canonical RequestPayload calculation stays 100% inside panGOlin.
		// Bracket bare IPv6 audience literals (e.g. "::1") so URL construction
		// succeeds cleanly.
		host := strings.TrimSpace(s.stack.PubKey.Protocol().Audience)
		if ip := net.ParseIP(host); ip != nil && ip.To4() == nil {
			host = "[" + host + "]"
		}
		u, err := url.ParseRequestURI(req.RequestURI)
		if err != nil {
			return contracts.ErrUnauthorized
		}
		u.Scheme = "http"
		u.Host = host
		hdr := make(http.Header)
		hdr.Set(protocol.HeaderDeviceKeyID, req.KeyID)
		hdr.Set(protocol.HeaderChallenge, req.Challenge)
		hdr.Set(protocol.HeaderSignature, req.Signature)
		httpReq := (&http.Request{
			Method:     req.Method,
			URL:        u,
			Host:       host,
			Header:     hdr,
			Body:       io.NopCloser(bytes.NewReader(req.Body)),
			RequestURI: req.RequestURI,
		}).WithContext(work)

		key, _, err := s.stack.PubKey.VerifyHTTPRequest(work, httpReq)
		if err != nil {
			return mapVerifyPubKeyErr(err)
		}
		acc, err := s.stack.IdentityStore.GetAccount(work, foundation.HostTenantID, key.Owner.ID)
		if err != nil {
			return contracts.ErrUnauthorized
		}
		if acc.State == modid.StateSuspended {
			return contracts.ErrAccountSuspended
		}
		if acc.State != modid.StateActive {
			return contracts.ErrUnauthorized
		}
		accView, err = s.mapAccountWithRoles(work, acc)
		if err != nil {
			return err
		}
		tp = contracts.TunnelPrincipal{
			PrincipalID:    acc.ID,
			Username:       acc.Username,
			DisplayName:    accView.DisplayName,
			CredentialID:   key.ID,
			CredentialKind: "device_key",
		}
		return nil
	})
	return tp, accView, err
}

func mapVerifyPubKeyErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, pubkeyauth.ErrRevoked):
		return contracts.ErrCredentialRevoked
	case errors.Is(err, pubkeyauth.ErrReplayDetected), errors.Is(err, pubkeyauth.ErrExpired), errors.Is(err, pubkeyauth.ErrNotFound):
		// Key existence was already checked before VerifyChallenge/VerifyHTTPRequest,
		// so ErrNotFound here means unknown challenge -> 409 Conflict.
		return contracts.ErrChallengeReplay
	case errors.Is(err, pubkeyauth.ErrInvalidSig), errors.Is(err, pubkeyauth.ErrInvalid):
		return contracts.ErrUnauthorized
	default:
		return err
	}
}

func mapPubKeyErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, pubkeyauth.ErrNotFound):
		return contracts.ErrNotFound
	case errors.Is(err, pubkeyauth.ErrConflict):
		return contracts.ErrConflict
	case errors.Is(err, pubkeyauth.ErrRevoked):
		return contracts.ErrCredentialRevoked
	case errors.Is(err, pubkeyauth.ErrExpired):
		return contracts.ErrNotFound
	case errors.Is(err, pubkeyauth.ErrInvalid):
		return fmt.Errorf("%w: %v", contracts.ErrInvalid, err)
	case errors.Is(err, scope.ErrDenied):
		return contracts.ErrForbidden
	case errors.Is(err, ratelimit.ErrBackendUnavailable):
		return contracts.ErrUnavailable
	default:
		return err
	}
}

func mapAPIKeyErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, apikey.ErrNotFound):
		return contracts.ErrNotFound
	case errors.Is(err, apikey.ErrConflict):
		return contracts.ErrConflict
	case errors.Is(err, apikey.ErrRevoked), errors.Is(err, apikey.ErrExpired):
		return contracts.ErrCredentialRevoked
	case errors.Is(err, apikey.ErrPermissionEscalation), errors.Is(err, scope.ErrDenied):
		return contracts.ErrForbidden
	case errors.Is(err, apikey.ErrInvalid):
		return fmt.Errorf("%w: %v", contracts.ErrInvalid, err)
	default:
		return err
	}
}

func mapDeviceKey(k pubkeyauth.Key) contracts.DeviceKey {
	return contracts.DeviceKey{
		ID:                    k.ID,
		PrincipalID:           k.Owner.ID,
		Hostname:              k.Hostname,
		Label:                 k.Label,
		Fingerprint:           k.Fingerprint,
		RegisteredFrom:        k.RegisteredFrom,
		RegisteredFromTrusted: k.RegisteredFromTrusted,
		Revoked:               k.Revoked,
		RevokedAt:             k.RevokedAt,
		RevokeReason:          k.RevokeReason,
		LastUsedAt:            k.LastUsedAt,
		CreatedAt:             k.CreatedAt,
	}
}

func mapDeviceEnrollment(e pubkeyauth.Enrollment) contracts.DeviceEnrollment {
	out := contracts.DeviceEnrollment{
		Handle:                e.Handle,
		Fingerprint:           e.Fingerprint,
		Hostname:              e.Hostname,
		Label:                 e.Label,
		RegisteredFrom:        e.RegisteredFrom,
		RegisteredFromTrusted: e.RegisteredFromTrusted,
		LoginURL:              e.LoginURL,
		Status:                e.Status,
		KeyID:                 e.KeyID,
		PollIntervalSeconds:   e.PollIntervalSeconds,
		ExpiresInSeconds:      e.ExpiresInSeconds,
		ExpiresAt:             e.ExpiresAt,
		CreatedAt:             e.CreatedAt,
	}
	if e.ApprovedOwner != nil {
		out.ApprovedOwnerID = e.ApprovedOwner.ID
	}
	return out
}

func mapAPIKey(k apikey.APIKey) contracts.APIKey {
	return contracts.APIKey{
		ID:           k.ID,
		PrincipalID:  k.Creator.ID,
		Name:         k.Name,
		Prefix:       k.Prefix,
		ExpiresAt:    k.ExpiresAt,
		Revoked:      k.RevokedAt != nil,
		RevokedAt:    k.RevokedAt,
		RevokeReason: k.RevokeReason,
		LastUsedAt:   k.LastUsedAt,
		CreatedAt:    k.CreatedAt,
	}
}
