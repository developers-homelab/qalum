// Package console implements the v0.2 web console session model
// (DESIGN.qalum-console.md, CN-010..CN-024).
//
// The shape in one paragraph: a browser gets a short-lived signed access token
// and a long-lived opaque refresh token. The access token carries identity, not
// authority -- `status` and `is_admin` are read from the store on every request
// (CN-012), because ID-036 and ID-057 require a suspension to take effect now
// rather than at token expiry. The refresh token rotates on every use and a
// replay kills the whole family (CN-013/CN-014).
//
// This means the JWT here buys a compact signed envelope and a shape browsers
// and proxies already understand -- not statelessness. The store lookup that
// makes revocation immediate is a local SQLite read, which is the cheaper half
// of the trade.
package console

import (
	"context"
	"errors"
	"time"
)

// Session is one browser session. It is not a tunnel session (that is
// routing.SessionRecord) and not a credential (CN-002).
type Session struct {
	ID                   string
	PrincipalID          string
	CreatedAt            time.Time
	LastSeenAt           time.Time
	ExpiresAt            time.Time
	RevokedAt            *time.Time
	RevokeReason         string
	UserAgent            string
	ClientAddress        string
	ClientAddressTrusted bool
}

// Live reports whether the session may still be used at time now: not revoked,
// inside its absolute lifetime, and not idle past the limit.
func (s *Session) Live(now time.Time, idleTimeout time.Duration) bool {
	if s == nil || s.RevokedAt != nil {
		return false
	}
	if !s.ExpiresAt.IsZero() && now.After(s.ExpiresAt) {
		return false
	}
	if idleTimeout > 0 && !s.LastSeenAt.IsZero() && now.Sub(s.LastSeenAt) > idleTimeout {
		return false
	}
	return true
}

// Refresh is one link in a session's refresh chain. The token itself is never
// stored -- only TokenHash (CN-013).
type Refresh struct {
	ID         string
	SessionID  string
	TokenHash  string
	IssuedAt   time.Time
	UsedAt     *time.Time
	ReplacedBy string
	RevokedAt  *time.Time
}

// Store persists console sessions and their refresh chains.
type Store interface {
	CreateSession(ctx context.Context, s *Session) error
	SessionByID(ctx context.Context, id string) (*Session, error)
	TouchSession(ctx context.Context, id string, at time.Time) error
	RevokeSession(ctx context.Context, id string, at time.Time, reason string) error
	// RevokeSessionsByPrincipal ends every live session of one principal and
	// reports how many it ended. Suspension (ID-057) and deletion use it with
	// no exception; a password change keeps the session that made it.
	RevokeSessionsByPrincipal(ctx context.Context, principalID, exceptSessionID string, at time.Time, reason string) (int, error)

	CreateRefresh(ctx context.Context, r *Refresh) error
	// RefreshByHash returns the row even when it has already been used or
	// revoked: distinguishing a replay (CN-014) from an unknown token is only
	// possible if a spent token is still findable.
	RefreshByHash(ctx context.Context, hash string) (*Refresh, error)
	MarkRefreshUsed(ctx context.Context, id, replacedBy string, at time.Time) error
	RevokeRefreshBySession(ctx context.Context, sessionID string, at time.Time) error
}

// Sentinel errors. The HTTP layer maps each to a status; none of them tell the
// caller which half of a credential pair was wrong.
var (
	// ErrNotFound is an unknown session or refresh token.
	ErrNotFound = errors.New("console: not found")
	// ErrSessionEnded covers revoked, expired and idled-out sessions. The
	// caller cannot tell which, and does not need to: the answer is log in
	// again.
	ErrSessionEnded = errors.New("console: session ended")
	// ErrRefreshReuse is a refresh token presented after it was rotated out.
	// The session family has been revoked by the time this is returned.
	ErrRefreshReuse = errors.New("console: refresh token reused")
	// ErrInvalidToken is a malformed, mis-signed, wrong-audience or expired
	// access token.
	ErrInvalidToken = errors.New("console: invalid token")
	// ErrSuspended is a live session whose principal is no longer active
	// (ID-036).
	ErrSuspended = errors.New("console: principal suspended")
)
