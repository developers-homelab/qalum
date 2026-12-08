package contracts

import (
	"context"
	"errors"
	"time"
)

// Page-size bounds for the session history ledger (CN-042).
const (
	DefaultSessionPageSize = 50
	MaxSessionPageSize     = 200
)

// Sentinel errors returned by modules/telemetry.
var (
	ErrNotFound      = errors.New("telemetry: session not found")
	ErrInvalidCursor = errors.New("telemetry: invalid cursor")
)

// SessionRecord is the durable audit record for a tunnel session (AUD-001).
// PrincipalID intentionally carries NO foreign key so history survives account
// deletion alongside PrincipalLabelSnapshot (ID-016 / AUD-012).
type SessionRecord struct {
	ID                     string     `json:"id"`
	PrincipalID            string     `json:"principal_id"`
	PrincipalLabelSnapshot string     `json:"principal_label_snapshot"`
	CredentialID           string     `json:"credential_id"`
	RequestedPrefix        string     `json:"requested_prefix"`
	AllocatedPrefix        string     `json:"allocated_prefix"`
	StartedAt              time.Time  `json:"started_at"`
	EndedAt                *time.Time `json:"ended_at,omitempty"`
	EndReason              string     `json:"end_reason,omitempty"`
	ClientAddress          string     `json:"client_address,omitempty"`
	ClientAddressTrusted   bool       `json:"client_address_trusted"`
	BytesIn                int64      `json:"bytes_in"`
	BytesOut               int64      `json:"bytes_out"`
	RequestCount           int64      `json:"request_count"`
}

// SessionFilter selects and keyset-pages tunnel session history (CN-042).
type SessionFilter struct {
	PrincipalID string
	Since       time.Time
	Until       time.Time
	OpenOnly    bool
	Cursor      string
	Limit       int
}

// SessionPage is one newest-first keyset page of tunnel sessions.
type SessionPage struct {
	Sessions   []*SessionRecord `json:"sessions"`
	NextCursor string           `json:"next_cursor,omitempty"`
}

// SessionLedgerPort is the exported contract of modules/telemetry.
type SessionLedgerPort interface {
	GetSession(ctx context.Context, id string) (*SessionRecord, error)
	ListSessions(ctx context.Context, f SessionFilter) (*SessionPage, error)
	CountSessionsByPrincipal(ctx context.Context, principalID string) (int, error)
	ReconcileOpenSessions(ctx context.Context, reason string) error
	PruneBefore(ctx context.Context, cutoff time.Time) (int64, error)
}
