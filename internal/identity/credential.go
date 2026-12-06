package identity

import "errors"

// credential.go holds the errors a tunnel credential fails with, whichever of
// the two of AUTH-001 it is.

// ErrInvalidToken is returned when a presented credential fails verification.
// The caller MUST map this to the terminal `failed` state (CLI-003).
var ErrInvalidToken = errors.New("identity: invalid credential")

// ErrRevoked is returned when a credential has been revoked.
var ErrRevoked = errors.New("identity: credential revoked")

// ErrSuspended is returned when the owning principal is suspended.
var ErrSuspended = errors.New("identity: principal suspended")
