package domain

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
)

const (
	// MinPasswordLength is the minimum local account password length enforced
	// on console password creation/change (CN-028).
	MinPasswordLength = 8
	// MaxPasswordBytes prevents Argon2id CPU/memory DoS from oversized inputs.
	MaxPasswordBytes = 1024
)

// MapStateToStatus converts panGOlin's identity.AccountState string into
// Qalum's external console AccountStatus contract ("pending" -> "pending_approval").
func MapStateToStatus(state string) contracts.AccountStatus {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "active":
		return contracts.StatusActive
	case "pending", "pending_approval":
		return contracts.StatusPendingApproval
	case "suspended":
		return contracts.StatusSuspended
	case "rejected":
		return contracts.StatusRejected
	default:
		return contracts.AccountStatus(state)
	}
}

// MapStatusToState converts Qalum's external AccountStatus string into
// panGOlin's identity.AccountState string ("pending_approval" -> "pending").
func MapStatusToState(status contracts.AccountStatus) string {
	switch strings.ToLower(strings.TrimSpace(string(status))) {
	case "active":
		return "active"
	case "pending", "pending_approval":
		return "pending"
	case "suspended":
		return "suspended"
	case "rejected":
		return "rejected"
	default:
		return strings.TrimSpace(string(status))
	}
}

// ValidatePassword checks console password strength rules (CN-028).
func ValidatePassword(password string) error {
	if utf8.RuneCountInString(password) < MinPasswordLength {
		return fmt.Errorf("%w: password must be at least %d characters", contracts.ErrInvalid, MinPasswordLength)
	}
	if len(password) > MaxPasswordBytes {
		return fmt.Errorf("%w: password exceeds maximum length", contracts.ErrInvalid)
	}
	if strings.TrimSpace(password) == "" {
		return fmt.Errorf("%w: password cannot be blank", contracts.ErrInvalid)
	}
	hasNonSpace := false
	for _, r := range password {
		if !unicode.IsSpace(r) {
			hasNonSpace = true
			break
		}
	}
	if !hasNonSpace {
		return fmt.Errorf("%w: password cannot be whitespace only", contracts.ErrInvalid)
	}
	return nil
}

// DisplayNameOrFallback returns displayName if non-blank, else username, else email, else id.
func DisplayNameOrFallback(displayName, username, email, id string) string {
	for _, candidate := range []string{displayName, username, email, id} {
		if s := strings.TrimSpace(candidate); s != "" {
			return s
		}
	}
	return ""
}

// RemainingActiveHolders returns how many distinct active principals in
// activeHolderIDs would remain if excludedPrincipalID lost the permission.
// Used by the CN-024 last-administrator guard without inspecting role names (AUTH-072).
func RemainingActiveHolders(activeHolderIDs []string, excludedPrincipalID string) int {
	seen := make(map[string]struct{}, len(activeHolderIDs))
	for _, id := range activeHolderIDs {
		id = strings.TrimSpace(id)
		if id == "" || id == excludedPrincipalID {
			continue
		}
		seen[id] = struct{}{}
	}
	return len(seen)
}
