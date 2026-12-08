package domain

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/developers-homelab/qalum/internal/server/modules/remote/contracts"
)

const (
	confirmationAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	maxRemoteHostname    = 255
)

// ParseRemoteDefault reads a system default: allow or deny.
func ParseRemoteDefault(s string) (contracts.RemoteAccess, bool) {
	switch v := contracts.RemoteAccess(strings.ToLower(strings.TrimSpace(s))); v {
	case contracts.RemoteAllow, contracts.RemoteDeny:
		return v, true
	}
	return "", false
}

// ParseRemoteAccess reads an account setting: follow, allow or deny.
func ParseRemoteAccess(s string) (contracts.RemoteAccess, bool) {
	if v := contracts.RemoteAccess(strings.ToLower(strings.TrimSpace(s))); v == contracts.RemoteFollow {
		return v, true
	}
	return ParseRemoteDefault(s)
}

// EffectiveRemoteAccess resolves RM-001 fail-closed.
func EffectiveRemoteAccess(def, account contracts.RemoteAccess) contracts.RemoteEligibility {
	if def != contracts.RemoteAllow {
		def = contracts.RemoteDeny
	}
	e := contracts.RemoteEligibility{Default: def, Access: account}
	switch account {
	case contracts.RemoteAllow, contracts.RemoteDeny:
		e.Effective, e.Source = account, "account"
	case contracts.RemoteFollow:
		e.Effective, e.Source = def, "default"
	default:
		e.Access, e.Effective, e.Source = contracts.RemoteDeny, contracts.RemoteDeny, "account"
	}
	return e
}

// ValidateRemotePublicKey verifies an Ed25519 public key length.
func ValidateRemotePublicKey(pub ed25519.PublicKey) error {
	if len(pub) != ed25519.PublicKeySize {
		return contracts.ErrRemoteBadKey
	}
	return nil
}

// NormalizeHostname trims and validates a device display hostname.
func NormalizeHostname(raw string) (string, error) {
	h := strings.TrimSpace(raw)
	if utf8.RuneCountInString(h) > maxRemoteHostname || strings.IndexFunc(h, unicode.IsControl) >= 0 {
		return "", contracts.ErrRemoteBadHostname
	}
	return h, nil
}

// NewConfirmationCode generates an 8-character Crockford Base32 pairing code (XXXX-XXXX).
func NewConfirmationCode() (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("remote: confirmation code: %w", err)
	}
	out := make([]byte, 0, 9)
	for i, b := range buf {
		if i == 4 {
			out = append(out, '-')
		}
		out = append(out, confirmationAlphabet[int(b)%len(confirmationAlphabet)])
	}
	return string(out), nil
}

// NormalizeConfirmationCode strips separators and maps Crockford lookalike letters.
func NormalizeConfirmationCode(code string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(code) {
		switch r {
		case '-', ' ', '\t':
			continue
		case 'O':
			r = '0'
		case 'I', 'L':
			r = '1'
		}
		b.WriteRune(r)
	}
	return b.String()
}

// ConfirmationDigest hashes a normalized confirmation code with SHA-256.
func ConfirmationDigest(code string) []byte {
	sum := sha256.Sum256([]byte(NormalizeConfirmationCode(code)))
	return sum[:]
}

// ApplyConfirmAttempt validates one confirmation code attempt on d.
// When the code mismatches, d.FailedAttempts is mutated and a non-nil
// *RemoteCodeMismatchError (or ErrRemotePairingExpired on the 5th miss) is
// returned with mutateCommitted=true so the caller persists the failed attempt.
func ApplyConfirmAttempt(d *contracts.RemoteDevice, code string, now time.Time) (mutateCommitted bool, err error) {
	switch d.StatusAt(now) {
	case contracts.RemoteActive:
		return false, contracts.ErrRemotePairingConfirmed
	case contracts.RemoteRevoked:
		return false, contracts.ErrRemotePairingRevoked
	case contracts.RemoteExpired:
		return false, contracts.ErrRemotePairingExpired
	}
	digest := ConfirmationDigest(code)
	if len(d.CodeDigest) == 0 || subtle.ConstantTimeCompare(d.CodeDigest, digest) != 1 {
		d.FailedAttempts++
		remaining := contracts.RemoteCodeAttempts - d.FailedAttempts
		if remaining <= 0 {
			return true, contracts.ErrRemotePairingExpired
		}
		return true, &contracts.RemoteCodeMismatchError{Remaining: remaining}
	}
	confirmed := now.UTC()
	d.Status = contracts.RemoteActive
	d.ConfirmedAt = &confirmed
	d.CodeDigest = nil
	d.FailedAttempts = 0
	return true, nil
}
