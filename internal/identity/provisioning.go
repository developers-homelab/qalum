package identity

import (
	"fmt"
)

// ProvisioningConfig holds the claim conditions of ID-042.
type ProvisioningConfig struct {
	ClaimMapping map[string]string // claim → required value (ID-042)
}

// ProvisioningService enforces the claim conditions on EVERY authentication
// (ID-043: a user who leaves the domain must lose access without an
// administrator noticing). Creating the account a sign-in names is the user
// service's (AUTH-050..AUTH-054).
type ProvisioningService struct {
	cfg ProvisioningConfig
}

// NewProvisioningService constructs the service.
func NewProvisioningService(cfg ProvisioningConfig) *ProvisioningService {
	return &ProvisioningService{cfg: cfg}
}

// evaluateClaims returns nil only if every condition matches the provided
// claims (ID-042). A missing or mismatching key is a refusal.
func evaluateClaims(claims, conditions map[string]string) error {
	for k, want := range conditions {
		got, ok := claims[k]
		if !ok || got != want {
			return fmt.Errorf("claim %q: want %q, got %q", k, want, got)
		}
	}
	return nil
}

// EvaluateConditions applies the configured claim conditions (ID-042) to one
// set of claims. ID-043 requires them on every authentication, so the console
// login path runs them on each sign-in.
func (s *ProvisioningService) EvaluateConditions(claims map[string]string) error {
	return evaluateClaims(claims, s.cfg.ClaimMapping)
}
