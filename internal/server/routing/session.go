package routing

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/developers-homelab/qalum/internal/db/ent"
	"github.com/developers-homelab/qalum/internal/db/ent/predicate"
	"github.com/developers-homelab/qalum/internal/db/ent/session"
	"github.com/developers-homelab/qalum/internal/identity"
)

// SessionRecord is the durable audit record for a tunnel session (AUD-001).
type SessionRecord struct {
	ID                     string
	PrincipalID            string // NOT a FK; survives principal delete (ID-016)
	PrincipalLabelSnapshot string
	CredentialID           string
	RequestedPrefix        string
	AllocatedPrefix        string
	StartedAt              time.Time
	EndedAt                *time.Time
	EndReason              string
	ClientAddress          string
	ClientAddressTrusted   bool
	BytesIn                int64
	BytesOut               int64
	RequestCount           int64
}

// SessionStore persists sessions (AUD-001..004).
type SessionStore interface {
	InsertSession(ctx context.Context, s *SessionRecord) error
	UpdateSessionOnClose(ctx context.Context, id string, endedAt time.Time, reason string, bytesIn, bytesOut int64, reqCount int64) error
	UpdateSessionOnReclaim(ctx context.Context, id string) error // AUD-003
	ReconcileOpenSessions(ctx context.Context, reason string) error
	SessionByID(ctx context.Context, id string) (*SessionRecord, error)
	ListSessions(ctx context.Context, f SessionFilter) (*SessionPage, error)
	CountSessionsByPrincipal(ctx context.Context, principalID string) (int, error)
}

// SessionFilter selects and pages the session history (ID-060 read side,
// CN-042 paging).
type SessionFilter struct {
	// PrincipalID limits the listing to one principal. The user console always
	// sets it, from the session rather than from a parameter (CN-022).
	PrincipalID string
	// Since and Until bound started_at. Zero values are open ends.
	Since, Until time.Time
	// OpenOnly limits the listing to rows with no ended_at. Note this is
	// history, not the live view: an open row after an unclean stop is a row
	// awaiting reconciliation (AUD-002), which is why CN-050 makes the live
	// view a separate source.
	OpenOnly bool
	Cursor   string
	Limit    int
}

// SessionPage is one page of session history.
type SessionPage struct {
	Sessions   []*SessionRecord
	NextCursor string
}

// ErrInvalidCursor is returned when a listing cursor was not issued by this
// store.
var ErrInvalidCursor = errors.New("routing: invalid cursor")

// entSessionStore implements SessionStore on the Ent client. principal_id is a
// plain column with no edge or foreign key (ID-016/R-13).
type entSessionStore struct {
	c *ent.Client
}

// NewSessionStore wraps c.
func NewSessionStore(c *ent.Client) SessionStore { return &entSessionStore{c: c} }

func (s *entSessionStore) InsertSession(ctx context.Context, r *SessionRecord) error {
	// ended_at stays NULL and end_reason is the empty string while open;
	// the counters are written as given.
	_, err := s.c.Session.Create().
		SetID(r.ID).
		SetPrincipalID(r.PrincipalID).
		SetPrincipalLabelSnapshot(r.PrincipalLabelSnapshot).
		SetCredentialID(r.CredentialID).
		SetRequestedPrefix(r.RequestedPrefix).
		SetAllocatedPrefix(r.AllocatedPrefix).
		SetStartedAt(stamp(r.StartedAt)).
		SetEndReason("").
		SetClientAddress(r.ClientAddress).
		SetClientAddressTrusted(r.ClientAddressTrusted).
		SetBytesIn(r.BytesIn).
		SetBytesOut(r.BytesOut).
		SetRequestCount(r.RequestCount).
		Save(ctx)
	return err
}

func (s *entSessionStore) UpdateSessionOnClose(ctx context.Context, id string, endedAt time.Time, reason string, bytesIn, bytesOut int64, reqCount int64) error {
	// A missing id affects no rows and is not an error, as before.
	_, err := s.c.Session.Update().
		Where(session.IDEQ(id)).
		SetEndedAt(stamp(endedAt)).
		SetEndReason(reason).
		SetBytesIn(bytesIn).
		SetBytesOut(bytesOut).
		SetRequestCount(reqCount).
		Save(ctx)
	return err
}

func (s *entSessionStore) UpdateSessionOnReclaim(ctx context.Context, id string) error {
	// AUD-003: reconnection within grace period continues the existing session.
	// We leave ended_at NULL and clear end_reason; the counters are kept.
	_, err := s.c.Session.Update().
		Where(session.IDEQ(id)).
		ClearEndedAt().
		SetEndReason("").
		Save(ctx)
	return err
}

// ReconcileOpenSessions closes rows left open after an unclean shutdown
// (AUD-002, ID-014). Sets end_reason to "error" (or the provided reason).
func (s *entSessionStore) ReconcileOpenSessions(ctx context.Context, reason string) error {
	if reason == "" {
		reason = "error"
	}
	_, err := s.c.Session.Update().
		Where(session.EndedAtIsNil()).
		SetEndedAt(time.Now().UTC().Format(reconcileStampLayout)).
		SetEndReason(reason).
		Save(ctx)
	return err
}

// SessionByID returns sql.ErrNoRows for an unknown id, the error this method
// has always returned.
func (s *entSessionStore) SessionByID(ctx context.Context, id string) (*SessionRecord, error) {
	row, err := s.c.Session.Get(ctx, id)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, sql.ErrNoRows
		}
		return nil, err
	}
	return sessionRecord(row), nil
}

// sessionRecord maps a stored row to the exported record.
func sessionRecord(row *ent.Session) *SessionRecord {
	r := &SessionRecord{
		ID:                     row.ID,
		PrincipalID:            row.PrincipalID,
		PrincipalLabelSnapshot: row.PrincipalLabelSnapshot,
		RequestedPrefix:        row.RequestedPrefix,
		AllocatedPrefix:        row.AllocatedPrefix,
		StartedAt:              parseStamp(row.StartedAt),
		ClientAddressTrusted:   row.ClientAddressTrusted,
		BytesIn:                row.BytesIn,
		BytesOut:               row.BytesOut,
		RequestCount:           row.RequestCount,
	}
	if row.CredentialID != nil {
		r.CredentialID = *row.CredentialID
	}
	if row.EndReason != nil {
		r.EndReason = *row.EndReason
	}
	if row.ClientAddress != nil {
		r.ClientAddress = *row.ClientAddress
	}
	if row.EndedAt != nil {
		t := parseStamp(*row.EndedAt)
		r.EndedAt = &t
	}
	return r
}

// Page-size bounds for the session listing (CN-042).
const (
	DefaultSessionPageSize = 50
	MaxSessionPageSize     = 200
)

// ListSessions returns one page of session history, newest first.
//
// Keyset paging on (started_at, id) for the same reason the principal listing
// uses it: sessions are inserted while an operator reads, and an OFFSET would
// silently shift rows past the reader.
func (s *entSessionStore) ListSessions(ctx context.Context, f SessionFilter) (*SessionPage, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = DefaultSessionPageSize
	}
	if limit > MaxSessionPageSize {
		limit = MaxSessionPageSize
	}

	var preds []predicate.Session
	if f.PrincipalID != "" {
		preds = append(preds, session.PrincipalIDEQ(f.PrincipalID))
	}
	if !f.Since.IsZero() {
		preds = append(preds, session.StartedAtGTE(stamp(f.Since)))
	}
	if !f.Until.IsZero() {
		preds = append(preds, session.StartedAtLTE(stamp(f.Until)))
	}
	if f.OpenOnly {
		preds = append(preds, session.EndedAtIsNil())
	}
	if f.Cursor != "" {
		startedAt, id, err := decodeSessionCursor(f.Cursor)
		if err != nil {
			return nil, err
		}
		// (started_at, id) < (cursor started_at, cursor id)
		preds = append(preds, session.Or(
			session.StartedAtLT(startedAt),
			session.And(session.StartedAtEQ(startedAt), session.IDLT(id)),
		))
	}

	rows, err := s.c.Session.Query().
		Where(preds...).
		Order(ent.Desc(session.FieldStartedAt), ent.Desc(session.FieldID)).
		Limit(limit + 1).
		All(ctx)
	if err != nil {
		return nil, err
	}

	page := &SessionPage{}
	for _, row := range rows {
		page.Sessions = append(page.Sessions, sessionRecord(row))
	}
	if len(page.Sessions) > limit {
		last := page.Sessions[limit-1]
		page.Sessions = page.Sessions[:limit]
		page.NextCursor = encodeSessionCursor(stamp(last.StartedAt), last.ID)
	}
	return page, nil
}

// CountSessionsByPrincipal reports how many session rows one principal has.
// The admin user view shows it so "delete this user" is a decision made with
// the size of the history in view (ID-059 keeps those rows).
func (s *entSessionStore) CountSessionsByPrincipal(ctx context.Context, principalID string) (int, error) {
	return s.c.Session.Query().Where(session.PrincipalIDEQ(principalID)).Count(ctx)
}

func encodeSessionCursor(startedAt, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(startedAt + "\x00" + id))
}

func decodeSessionCursor(cursor string) (startedAt, id string, err error) {
	raw, derr := base64.RawURLEncoding.DecodeString(cursor)
	if derr != nil {
		return "", "", ErrInvalidCursor
	}
	parts := strings.SplitN(string(raw), "\x00", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", ErrInvalidCursor
	}
	return parts[0], parts[1], nil
}

// reconcileStampLayout is the layout the reconcile update has always written
// for ended_at (millisecond precision); parseStamp reads it as RFC3339.
const reconcileStampLayout = "2006-01-02T15:04:05.000Z"

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }
func parseStamp(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

// identity import marker so the package compiles even if unused now.
var _ identity.CloseReason
