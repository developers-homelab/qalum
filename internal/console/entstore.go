package console

import (
	"context"
	"fmt"
	"time"

	"github.com/developers-homelab/qalum/internal/db/ent"
	"github.com/developers-homelab/qalum/internal/db/ent/consolerefresh"
	"github.com/developers-homelab/qalum/internal/db/ent/consolesession"
	"github.com/developers-homelab/qalum/internal/db/ent/predicate"
)

// entstore.go implements Store against the database (tables console_session
// and console_refresh). Timestamps are RFC3339Nano UTC strings, matching
// internal/identity/sqlitestore.

// EntStore is the database-backed console session store.
type EntStore struct {
	c *ent.Client
}

// NewEntStore wraps c.
func NewEntStore(c *ent.Client) *EntStore { return &EntStore{c: c} }

func (s *EntStore) CreateSession(ctx context.Context, sess *Session) error {
	return s.c.ConsoleSession.Create().
		SetID(sess.ID).SetPrincipalID(sess.PrincipalID).
		SetCreatedAt(stamp(sess.CreatedAt)).SetLastSeenAt(stamp(sess.LastSeenAt)).
		SetExpiresAt(stamp(sess.ExpiresAt)).
		SetUserAgent(sess.UserAgent).SetClientAddress(sess.ClientAddress).
		SetClientAddressTrusted(sess.ClientAddressTrusted).
		Exec(ctx)
}

func (s *EntStore) SessionByID(ctx context.Context, id string) (*Session, error) {
	row, err := s.c.ConsoleSession.Get(ctx, id)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	sess := &Session{
		ID:                   row.ID,
		PrincipalID:          row.PrincipalID,
		CreatedAt:            parseStamp(row.CreatedAt),
		LastSeenAt:           parseStamp(row.LastSeenAt),
		ExpiresAt:            parseStamp(row.ExpiresAt),
		RevokeReason:         row.RevokeReason,
		UserAgent:            row.UserAgent,
		ClientAddress:        row.ClientAddress,
		ClientAddressTrusted: row.ClientAddressTrusted,
	}
	if row.RevokedAt != nil {
		t := parseStamp(*row.RevokedAt)
		sess.RevokedAt = &t
	}
	return sess, nil
}

func (s *EntStore) TouchSession(ctx context.Context, id string, at time.Time) error {
	_, err := s.c.ConsoleSession.Update().
		Where(consolesession.IDEQ(id), consolesession.RevokedAtIsNil()).
		SetLastSeenAt(stamp(at)).Save(ctx)
	return err
}

// RevokeSession is idempotent: an already-revoked session keeps its first
// revocation time and reason, so the audit trail records when it actually
// ended.
func (s *EntStore) RevokeSession(ctx context.Context, id string, at time.Time, reason string) error {
	_, err := s.c.ConsoleSession.Update().
		Where(consolesession.IDEQ(id), consolesession.RevokedAtIsNil()).
		SetRevokedAt(stamp(at)).SetRevokeReason(reason).Save(ctx)
	return err
}

func (s *EntStore) RevokeSessionsByPrincipal(ctx context.Context, principalID, exceptSessionID string, at time.Time, reason string) (n int, err error) {
	tx, err := s.c.Tx(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	which := []predicate.ConsoleSession{consolesession.PrincipalIDEQ(principalID)}
	if exceptSessionID != "" {
		which = append(which, consolesession.IDNEQ(exceptSessionID))
	}
	n, err = tx.ConsoleSession.Update().
		Where(append(which, consolesession.RevokedAtIsNil())...).
		SetRevokedAt(stamp(at)).SetRevokeReason(reason).Save(ctx)
	if err != nil {
		return 0, err
	}
	// The refresh chains of those sessions go too, or a revoked session could
	// still be rotated back into an access token. That covers every session
	// the principal has, including ones revoked earlier -- except the one the
	// caller is keeping.
	ids, err := tx.ConsoleSession.Query().
		Where(which...).IDs(ctx)
	if err != nil {
		return n, err
	}
	if len(ids) > 0 {
		if _, err := tx.ConsoleRefresh.Update().
			Where(consolerefresh.SessionIDIn(ids...), consolerefresh.RevokedAtIsNil()).
			SetRevokedAt(stamp(at)).Save(ctx); err != nil {
			return n, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return n, nil
}

func (s *EntStore) CreateRefresh(ctx context.Context, r *Refresh) error {
	return s.c.ConsoleRefresh.Create().
		SetID(r.ID).SetSessionID(r.SessionID).SetTokenHash(r.TokenHash).
		SetIssuedAt(stamp(r.IssuedAt)).Exec(ctx)
}

func (s *EntStore) RefreshByHash(ctx context.Context, hash string) (*Refresh, error) {
	if hash == "" {
		return nil, ErrNotFound
	}
	row, err := s.c.ConsoleRefresh.Query().Where(consolerefresh.TokenHashEQ(hash)).Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	r := &Refresh{
		ID:        row.ID,
		SessionID: row.SessionID,
		TokenHash: row.TokenHash,
		IssuedAt:  parseStamp(row.IssuedAt),
	}
	if row.UsedAt != nil {
		t := parseStamp(*row.UsedAt)
		r.UsedAt = &t
	}
	if row.ReplacedBy != nil {
		r.ReplacedBy = *row.ReplacedBy
	}
	if row.RevokedAt != nil {
		t := parseStamp(*row.RevokedAt)
		r.RevokedAt = &t
	}
	return r, nil
}

// MarkRefreshUsed spends a refresh token. The WHERE clause makes it a
// compare-and-set: two requests racing with the same token produce one winner,
// and the loser sees used_at already set and is treated as a replay (CN-014).
func (s *EntStore) MarkRefreshUsed(ctx context.Context, id, replacedBy string, at time.Time) error {
	n, err := s.c.ConsoleRefresh.Update().
		Where(consolerefresh.IDEQ(id), consolerefresh.UsedAtIsNil()).
		SetUsedAt(stamp(at)).SetReplacedBy(replacedBy).Save(ctx)
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("%w: refresh token already spent", ErrRefreshReuse)
	}
	return nil
}

func (s *EntStore) RevokeRefreshBySession(ctx context.Context, sessionID string, at time.Time) error {
	_, err := s.c.ConsoleRefresh.Update().
		Where(consolerefresh.SessionIDEQ(sessionID), consolerefresh.RevokedAtIsNil()).
		SetRevokedAt(stamp(at)).Save(ctx)
	return err
}

func stamp(t time.Time) string {
	if t.IsZero() {
		return time.Now().UTC().Format(time.RFC3339Nano)
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func parseStamp(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}
