// Package identity owns principals, the two tunnel credentials of AUTH-001
// (device keys and API keys), local-account authentication, and the
// credential→active channel map used by revocation (ID-034).
//
// Conventions:
//   - A principal is keyed on (issuer, subject) — never email (ID-010).
//   - email is display-only and gated on email_verified (ID-011).
//   - Local accounts share the principal table with issuer="local" (ID-012).
//   - A tunnel credential carries last_used_at and revoked_at (ID-033).
//   - An API key secret carries >=128 bits of entropy and is SHA-256 hashed
//     (ID-031); a device key has no secret on the server at all (AUTH-002).
//     Argon2id is reserved for low-entropy passwords (ID-021).
package identity

import (
	"context"
	"errors"
	"time"
)

// Principal is a person or service identity. Email is display-only (ID-011).
type Principal struct {
	ID            string
	Issuer        string // OIDC issuer URL, or "local"
	Subject       string // sub claim, or local username
	DisplayName   string
	Email         string
	EmailVerified bool
	IsAdmin       bool
	Status        Status
	CreatedAt     time.Time
}

// Status of a principal. active|suspended (ID-036).
type Status string

const (
	StatusActive    Status = "active"
	StatusSuspended Status = "suspended"
)

// CredentialKind names which of the two tunnel credentials of AUTH-001 opened
// a channel. It is on the record so a session row, an audit event and a
// console list can say which one it was without a second lookup.
type CredentialKind string

const (
	// KindDeviceKey is a machine's Ed25519 key pair (AUTH-002). The server
	// holds only the public half.
	KindDeviceKey CredentialKind = "device_key"
	// KindAPIKey is a secret created in the console for a machine with nobody
	// at the keyboard (AUTH-004).
	KindAPIKey CredentialKind = "api_key"
)

// Credential is what authenticated a control channel. A device key and an API
// key resolve to this same shape, which is why Kind exists: the caller needs
// to know which table to go back to.
type Credential struct {
	ID          string // the device key's or the API key's id
	Label       string
	PrincipalID string
	Kind        CredentialKind
	CreatedAt   time.Time
	LastUsedAt  time.Time
	RevokedAt   *time.Time
}

// IsRevoked reports whether the credential has been revoked.
func (c *Credential) IsRevoked() bool { return c.RevokedAt != nil }

// ErrNotFound is returned when a principal or credential does not exist.
var ErrNotFound = errors.New("identity: not found")

// ErrAlreadyExists is returned when a (issuer, subject) or credential id
// already exists.
var ErrAlreadyExists = errors.New("identity: already exists")

// ErrUnavailable is returned when the store holding short-lived login state
// (challenges, pending registrations, the password throttle) cannot be
// reached, or has no room. It is the server's failure, not the caller's: it
// MUST NOT be reported as an expired challenge, a bad key or a wrong password,
// because the caller would then act on a reason that is not true.
var ErrUnavailable = errors.New("identity: login state store unavailable")

// ErrInvalidCursor is returned when a listing cursor is not one this store
// issued. It is a client error, not a server one: the caller sent a value it
// did not get from a previous page.
var ErrInvalidCursor = errors.New("identity: invalid cursor")

// PrincipalStore is the persistence interface for principals.
type PrincipalStore interface {
	CreatePrincipal(ctx context.Context, p *Principal) error
	PrincipalByID(ctx context.Context, id string) (*Principal, error)
	PrincipalByKey(ctx context.Context, issuer, subject string) (*Principal, error)
	UpdatePrincipal(ctx context.Context, p *Principal) error
	SetPrincipalStatus(ctx context.Context, id string, status Status) error
}

// PrincipalFilter selects and pages a principal listing (CN-042). Listing is
// separate from PrincipalStore because most callers only resolve one principal
// and should not have to implement paging to do it.
type PrincipalFilter struct {
	// Status limits the listing to active or suspended principals. Empty
	// means both.
	Status Status
	// Role limits the listing to principals holding that role. Empty means
	// any.
	Role string
	// Query limits the listing to principals whose display name or account
	// (the local username) contains it, ignoring case. Empty means any.
	Query string
	// OldestFirst pages from the oldest principal instead of the newest. The
	// approval queue reads this way: first come, first decided.
	OldestFirst bool
	// Cursor continues a previous page. It is opaque to the caller and comes
	// from the previous result.
	Cursor string
	// Limit is the page size. Zero takes the default; the store caps it.
	Limit int
}

// PrincipalPage is one page of a listing. NextCursor is empty on the last
// page, which is how a caller knows to stop -- rather than by comparing the
// row count to the limit, which is wrong exactly when the last page is full.
type PrincipalPage struct {
	Principals []*Principal
	NextCursor string
}

// PrincipalLister is the listing half of the principal store.
type PrincipalLister interface {
	ListPrincipals(ctx context.Context, f PrincipalFilter) (*PrincipalPage, error)
	CountPrincipals(ctx context.Context) (int, error)
	// CountPrincipalsByStatus counts the principals at one status. A paged
	// listing cannot say how long the queue is; the overview's "awaiting
	// approval" needs exactly that.
	CountPrincipalsByStatus(ctx context.Context, status Status) (int, error)
	// CountAdmins reports how many active principals hold the admin flag.
	// CN-024 needs it to refuse the operation that would leave none.
	CountAdmins(ctx context.Context) (int, error)
}
