package console

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
)

// service.go is the session lifecycle: login, rotation, resolution, logout.

// Audit event types recorded from this package. They mirror the audit
// package's constants; the strings are duplicated here so console does not
// depend on the audit implementation, only on the recorder interface.
const (
	auditConsoleLogin          = "console_login"
	auditConsoleLoginFailure   = "console_login_failure"
	auditConsoleLogout         = "console_logout"
	auditConsoleSessionRevoked = "console_session_revoked"
	auditConsoleRefresh        = "console_refresh"
	auditConsoleRefreshReuse   = "console_refresh_reuse"

	// Administrative actions (CN-023/ID-058). Each is recorded against the
	// affected principal, with the acting one in the detail.
	auditPrincipalCreated   = "principal_created"
	auditPrincipalModified  = "principal_modified"
	auditPrincipalSuspended = "principal_suspended"
	auditPrincipalResumed   = "principal_resumed"
	auditPrincipalDeleted   = "principal_deleted"
	auditCredentialRevoked  = "credential_revoked"
	auditConnectionClosed   = "connection_closed"

	// The events the 2026-09-06 authentication design adds. They are named
	// after what happened rather than after the endpoint, so a reader of the
	// trail does not have to know the API to follow it.
	auditAPIKeyCreated     = "api_key_created"
	auditDeviceKeyApproved = "device_key_approved"
	auditDeviceKeyRejected = "device_key_rejected"
	// auditDeviceKeyConfirmationIssued: an account that asks for a code
	// approved a login, and was shown one (AUTH-026). The key does not exist
	// until the code is typed into the CLI.
	auditDeviceKeyConfirmationIssued = "device_key_confirmation_issued"
	auditIdentityBound               = "identity_bound"
	auditIdentityUnbound             = "identity_unbound"
	auditRoleGranted                 = "role_granted"
	auditRoleRevoked                 = "role_revoked"
	// auditRoleCreated / auditRoleUpdated / auditRoleDeleted: a custom role
	// was created, renamed or had its description changed, or deleted with
	// its holders and grants (roles:write). The detail names the role.
	auditRoleCreated = "role_created"
	auditRoleUpdated = "role_updated"
	auditRoleDeleted = "role_deleted"
	// auditPermissionGranted / auditPermissionRevoked: a permission was
	// granted to, or taken from, a role or an account (AUTH-070). The detail
	// names the permission and the grant's provider and key.
	auditPermissionGranted = "permission_granted"
	auditPermissionRevoked = "permission_revoked"
	auditUserApproved      = "user_approved"
	auditUserRejected      = "user_rejected"
	// auditPasswordChanged: a local account's password was set, by the
	// account itself or by a holder of users:write ("self" in the detail
	// says which). auditPasswordChangeFailure: the current password offered
	// for a change was refused. Neither carries any password material.
	auditPasswordChanged       = "password_changed"
	auditPasswordChangeFailure = "password_change_failure"
	// CN-083: an administrator reading somebody else's detail is itself a
	// recorded action. Seeing another person's addresses, devices and usage is
	// a power, and exercising it leaves a trace.
	auditForeignDetailRead = "foreign_detail_read"
)

// touchInterval bounds how often a request writes last_seen_at. At the
// console's five-second poll (CN-075) an unthrottled touch would be a database
// write every five seconds per open tab, to maintain a field whose only use is
// an idle timeout measured in days. This is Q-2 of the identity design applied
// to a field with the same shape.
const touchInterval = time.Minute

// AuditRecorder is the subset of the audit service this package needs.
type AuditRecorder interface {
	Record(ctx context.Context, principalID, credentialID, eventType string, detail map[string]interface{}) error
}

// PrincipalReader is the store read that makes CN-012 true: authority comes
// from the principal row at the time of use, never from the token.
type PrincipalReader interface {
	PrincipalByID(ctx context.Context, id string) (*identity.Principal, error)
}

// Options configures the session lifetimes (§9.1 of the console design).
type Options struct {
	SessionTTL  time.Duration
	IdleTimeout time.Duration
	// SessionTTLFunc and IdleTimeoutFunc, when set, are read at each use in
	// place of the two above: an administrator changes them at run time. A
	// non-positive answer falls back to the field.
	SessionTTLFunc  func() time.Duration
	IdleTimeoutFunc func() time.Duration
}

// Service owns console sessions.
type Service struct {
	store      Store
	principals PrincipalReader
	tokens     *TokenIssuer
	audit      AuditRecorder
	logger     *slog.Logger
	opts       Options
	now        func() time.Time
}

// NewService constructs the session service. now may be nil (time.Now).
func NewService(store Store, principals PrincipalReader, tokens *TokenIssuer, rec AuditRecorder, logger *slog.Logger, opts Options, now func() time.Time) (*Service, error) {
	if store == nil || principals == nil || tokens == nil {
		return nil, errors.New("console: service needs a store, a principal reader and a token issuer")
	}
	if opts.SessionTTL <= 0 {
		return nil, fmt.Errorf("console: sessionTTL is %s, want positive", opts.SessionTTL)
	}
	if now == nil {
		now = time.Now
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		store:      store,
		principals: principals,
		tokens:     tokens,
		audit:      rec,
		logger:     logger,
		opts:       opts,
		now:        now,
	}, nil
}

// SessionMeta is what the request tells us about where a session came from.
// ClientAddress is the resolved address (TP-014), not the raw peer, so a
// client cannot choose what gets recorded.
type SessionMeta struct {
	UserAgent            string
	ClientAddress        string
	ClientAddressTrusted bool
}

// Issued is the result of a login or a rotation. RefreshToken is the only time
// that value exists outside the browser (CN-013).
type Issued struct {
	AccessToken  string
	ExpiresIn    time.Duration
	RefreshToken string
	Session      *Session
	Principal    *identity.Principal
}

// Login opens a session for an already-authenticated principal. Authentication
// itself belongs to the caller: local password (ID-020) or OIDC (ID-044..046).
func (s *Service) Login(ctx context.Context, p *identity.Principal, meta SessionMeta) (*Issued, error) {
	if p == nil || p.ID == "" {
		return nil, errors.New("console: login needs a principal")
	}
	if p.Status != identity.StatusActive {
		return nil, ErrSuspended
	}
	now := s.now().UTC()
	id, err := randomID()
	if err != nil {
		return nil, err
	}
	sess := &Session{
		ID:                   id,
		PrincipalID:          p.ID,
		CreatedAt:            now,
		LastSeenAt:           now,
		ExpiresAt:            now.Add(s.sessionTTL()),
		UserAgent:            truncate(meta.UserAgent, 256),
		ClientAddress:        meta.ClientAddress,
		ClientAddressTrusted: meta.ClientAddressTrusted,
	}
	if err := s.store.CreateSession(ctx, sess); err != nil {
		return nil, fmt.Errorf("console: create session: %w", err)
	}
	issued, err := s.issue(ctx, sess, p)
	if err != nil {
		return nil, err
	}
	s.record(ctx, p.ID, auditConsoleLogin, map[string]interface{}{
		"session_id":      sess.ID,
		"client_address":  sess.ClientAddress,
		"address_trusted": sess.ClientAddressTrusted,
	})
	return issued, nil
}

// RecordLoginFailure audits a rejected login attempt (AUD-006). principalID is
// empty when the account does not exist, which is the common case and the one
// that must not be distinguishable to the caller.
func (s *Service) RecordLoginFailure(ctx context.Context, principalID, username, reason, clientAddress string, addressTrusted bool) {
	s.RecordLoginFailureVia(ctx, principalID, username, reason, clientAddress, addressTrusted, nil)
}

// RecordLoginFailureVia is RecordLoginFailure for a sign-in that did not use
// the password form: extra says how it came (`method`, `provider`).
func (s *Service) RecordLoginFailureVia(ctx context.Context, principalID, username, reason, clientAddress string, addressTrusted bool, extra map[string]interface{}) {
	detail := map[string]interface{}{
		"username":       username,
		"reason":         reason,
		"client_address": clientAddress,
		// Whether that address can be believed. `console_login` has carried
		// this since trusted proxies existed; the failure record did not --
		// and failed logins are precisely the events read to work out where an
		// attempt came from. An address with nothing to say how it was
		// obtained cannot be acted on.
		"address_trusted": addressTrusted,
	}
	for k, v := range extra {
		detail[k] = v
	}
	s.record(ctx, principalID, auditConsoleLoginFailure, detail)
}

// Refresh rotates a refresh token (CN-013) and returns a new access token.
//
// The order of the two writes matters. The presented token is marked spent
// before its successor is stored, so a failure between them leaves the session
// with no usable refresh token -- the user logs in again -- rather than two
// valid ones.
func (s *Service) Refresh(ctx context.Context, presented string, meta SessionMeta) (*Issued, error) {
	if presented == "" {
		return nil, ErrNotFound
	}
	now := s.now().UTC()
	row, err := s.store.RefreshByHash(ctx, HashRefreshToken(presented))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("console: read refresh token: %w", err)
	}

	// CN-014: a token that has already been rotated out is a replay. Either the
	// value leaked or two tabs raced; the first is an incident and the second
	// costs one login, so the whole family goes.
	if row.UsedAt != nil {
		if rerr := s.revokeFamily(ctx, row.SessionID, now, "refresh_reuse"); rerr != nil {
			s.logger.Error("console session not revoked after refresh reuse",
				"error", rerr, "session_id", row.SessionID)
		}
		principalID := ""
		if sess, serr := s.store.SessionByID(ctx, row.SessionID); serr == nil {
			principalID = sess.PrincipalID
		}
		s.record(ctx, principalID, auditConsoleRefreshReuse, map[string]interface{}{
			"session_id":     row.SessionID,
			"refresh_id":     row.ID,
			"replaced_by":    row.ReplacedBy,
			"client_address": meta.ClientAddress,
		})
		return nil, ErrRefreshReuse
	}
	if row.RevokedAt != nil {
		return nil, ErrSessionEnded
	}

	sess, err := s.store.SessionByID(ctx, row.SessionID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrSessionEnded
		}
		return nil, fmt.Errorf("console: read session: %w", err)
	}
	if !sess.Live(now, s.idleTimeout()) {
		return nil, ErrSessionEnded
	}
	p, err := s.principal(ctx, sess.PrincipalID)
	if err != nil {
		return nil, err
	}

	nextID, err := randomID()
	if err != nil {
		return nil, err
	}
	if err := s.store.MarkRefreshUsed(ctx, row.ID, nextID, now); err != nil {
		// The store spends the token with a compare-and-set, so this is the
		// same replay as above seen one layer down: two requests presented the
		// one token and this is the loser. CN-014 does not distinguish a race
		// from a leak, and cannot -- both look like one token used twice.
		if errors.Is(err, ErrRefreshReuse) {
			if rerr := s.revokeFamily(ctx, sess.ID, now, "refresh_reuse"); rerr != nil {
				s.logger.Error("console session not revoked after refresh reuse",
					"error", rerr, "session_id", sess.ID)
			}
			s.record(ctx, sess.PrincipalID, auditConsoleRefreshReuse, map[string]interface{}{
				"session_id":     sess.ID,
				"refresh_id":     row.ID,
				"raced":          true,
				"client_address": meta.ClientAddress,
			})
			return nil, ErrRefreshReuse
		}
		return nil, fmt.Errorf("console: mark refresh used: %w", err)
	}
	if err := s.store.TouchSession(ctx, sess.ID, now); err != nil {
		return nil, fmt.Errorf("console: touch session: %w", err)
	}
	sess.LastSeenAt = now
	issued, err := s.issueWithID(ctx, sess, p, nextID)
	if err != nil {
		return nil, err
	}
	// CN-020 names refresh rotation among the session events that are
	// audited; only the reuse of a rotated token was. One row per access
	// token's lifetime (5 minutes by default) per open console.
	s.record(ctx, sess.PrincipalID, auditConsoleRefresh, map[string]interface{}{
		"session_id":      sess.ID,
		"client_address":  meta.ClientAddress,
		"address_trusted": meta.ClientAddressTrusted,
	})
	return issued, nil
}

// Resolve authenticates a request from its access token. It is the enforcement
// point for CN-012 and CN-016: the token proves who, the store decides whether
// that identity may still act.
func (s *Service) Resolve(ctx context.Context, accessToken string) (*identity.Principal, *Session, error) {
	claims, err := s.tokens.Verify(accessToken)
	if err != nil {
		return nil, nil, err
	}
	now := s.now().UTC()
	sess, err := s.store.SessionByID(ctx, claims.SessionID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			// The session is gone (logged out, revoked, or the database was
			// replaced). Not an invalid token -- a token for a session that
			// has ended.
			return nil, nil, ErrSessionEnded
		}
		return nil, nil, fmt.Errorf("console: read session: %w", err)
	}
	if sess.PrincipalID != claims.Subject {
		// A signed token whose sid and sub disagree cannot have been issued by
		// this service.
		return nil, nil, ErrInvalidToken
	}
	if !sess.Live(now, s.idleTimeout()) {
		return nil, nil, ErrSessionEnded
	}
	p, err := s.principal(ctx, sess.PrincipalID)
	if err != nil {
		return nil, nil, err
	}
	if now.Sub(sess.LastSeenAt) >= touchInterval {
		if err := s.store.TouchSession(ctx, sess.ID, now); err != nil {
			// A failed touch shortens the idle window at worst; refusing the
			// request would turn a bookkeeping fault into an outage.
			s.logger.Warn("console session last_seen not updated", "error", err, "session_id", sess.ID)
		} else {
			sess.LastSeenAt = now
		}
	}
	return p, sess, nil
}

// Logout revokes one session (CN-016). Clearing the cookie is not enough: the
// refresh token would still be presentable from anywhere it had been copied.
func (s *Service) Logout(ctx context.Context, sess *Session) error {
	if sess == nil {
		return nil
	}
	now := s.now().UTC()
	if err := s.revokeFamily(ctx, sess.ID, now, "logout"); err != nil {
		return err
	}
	s.record(ctx, sess.PrincipalID, auditConsoleLogout, map[string]interface{}{
		"session_id": sess.ID,
	})
	return nil
}

// RevokeByPrincipal ends every console session of one principal. Suspension
// (ID-057) and deletion (ID-051) call it so a suspended user is out of the
// console as well as off the Control Channel.
func (s *Service) RevokeByPrincipal(ctx context.Context, principalID, reason string) (int, error) {
	return s.RevokeOtherSessions(ctx, principalID, "", reason)
}

// RevokeOtherSessions ends every console session of one principal except
// keepSessionID. A password change uses it: whoever held the old password is
// signed out everywhere, and the browser that set the new one stays in. An
// empty keepSessionID ends them all.
func (s *Service) RevokeOtherSessions(ctx context.Context, principalID, keepSessionID, reason string) (int, error) {
	now := s.now().UTC()
	n, err := s.store.RevokeSessionsByPrincipal(ctx, principalID, keepSessionID, now, reason)
	if err != nil {
		return 0, fmt.Errorf("console: revoke sessions: %w", err)
	}
	if n > 0 {
		s.record(ctx, principalID, auditConsoleSessionRevoked, map[string]interface{}{
			"sessions": n,
			"reason":   reason,
		})
	}
	return n, nil
}

// --- internals ---

// issue mints a refresh row and an access token for a session.
func (s *Service) issue(ctx context.Context, sess *Session, p *identity.Principal) (*Issued, error) {
	id, err := randomID()
	if err != nil {
		return nil, err
	}
	return s.issueWithID(ctx, sess, p, id)
}

func (s *Service) issueWithID(ctx context.Context, sess *Session, p *identity.Principal, refreshID string) (*Issued, error) {
	token, hash, err := newRefreshToken()
	if err != nil {
		return nil, err
	}
	if err := s.store.CreateRefresh(ctx, &Refresh{
		ID:        refreshID,
		SessionID: sess.ID,
		TokenHash: hash,
		IssuedAt:  s.now().UTC(),
	}); err != nil {
		return nil, fmt.Errorf("console: create refresh token: %w", err)
	}
	access, err := s.tokens.Issue(p.ID, sess.ID)
	if err != nil {
		return nil, err
	}
	return &Issued{
		AccessToken:  access,
		ExpiresIn:    s.tokens.TTL(),
		RefreshToken: token,
		Session:      sess,
		Principal:    p,
	}, nil
}

// revokeFamily ends the session and every refresh token in its chain.
func (s *Service) revokeFamily(ctx context.Context, sessionID string, at time.Time, reason string) error {
	if err := s.store.RevokeSession(ctx, sessionID, at, reason); err != nil && !errors.Is(err, ErrNotFound) {
		return fmt.Errorf("console: revoke session: %w", err)
	}
	if err := s.store.RevokeRefreshBySession(ctx, sessionID, at); err != nil {
		return fmt.Errorf("console: revoke refresh chain: %w", err)
	}
	return nil
}

// principal reads the principal and applies CN-012: a suspended account is
// refused now, not at token expiry.
func (s *Service) principal(ctx context.Context, id string) (*identity.Principal, error) {
	p, err := s.principals.PrincipalByID(ctx, id)
	if err != nil {
		if errors.Is(err, identity.ErrNotFound) {
			// ID-059 keeps the audit rows; the session is not usable.
			return nil, ErrSessionEnded
		}
		return nil, fmt.Errorf("console: read principal: %w", err)
	}
	if p.Status != identity.StatusActive {
		return nil, ErrSuspended
	}
	return p, nil
}

// record writes an audit event. A failure is logged, never propagated: the
// action already happened, and an audit-store fault should not be reported to
// the user as a failed login.
func (s *Service) record(ctx context.Context, principalID, event string, detail map[string]interface{}) {
	if s.audit == nil {
		return
	}
	if err := s.audit.Record(ctx, principalID, "", event, detail); err != nil {
		s.logger.Error("console audit event not recorded", "event", event, "error", err)
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// sessionTTL is the absolute lifetime given to a session created now.
func (s *Service) sessionTTL() time.Duration {
	if s.opts.SessionTTLFunc != nil {
		if d := s.opts.SessionTTLFunc(); d > 0 {
			return d
		}
	}
	return s.opts.SessionTTL
}

// idleTimeout is how long a session may go unused, as of now.
func (s *Service) idleTimeout() time.Duration {
	if s.opts.IdleTimeoutFunc != nil {
		if d := s.opts.IdleTimeoutFunc(); d > 0 {
			return d
		}
	}
	return s.opts.IdleTimeout
}
