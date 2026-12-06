package identity

import (
	"github.com/developers-homelab/qalum/internal/server/oidcauth"
)

// OIDCAuth is what the console sign-in asks of verified OIDC claims (ID-046):
// whether the configured claim conditions let them in (ID-042/ID-043), and
// whether they carry the admin claim. The IdP tokens are NOT retained
// (CD-007), and a sign-in is never exchanged for a tunnel credential
// (AUTH-001): finding or creating the account is the user service's
// (AUTH-050).
type OIDCAuth struct {
	Provisioning *ProvisioningService
	// AdminClaim is the [key, value] that grants the admin role to an account
	// created from a sign-in (ID-043). Nil/empty grants nothing.
	AdminClaim [2]string
}

// flattenClaims converts map[string]interface{} (from the OIDC token) to
// map[string]string for condition evaluation (ID-042).
func flattenClaims(raw map[string]interface{}) map[string]string {
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		switch val := v.(type) {
		case string:
			out[k] = val
		case bool:
			if val {
				out[k] = "true"
			} else {
				out[k] = "false"
			}
		default:
			// Best-effort: num values are handled as strings.
			if s, ok := any(v).(interface{ String() string }); ok {
				out[k] = s.String()
			}
		}
	}
	return out
}

// isPrincipleAdminEligible checks whether the claims match the admin condition
// (ID-043: admin auto-promote on the FIRST successful auth only).
func isPrincipleAdminEligible(claims map[string]string, adminClaim [2]string) bool {
	key, want := adminClaim[0], adminClaim[1]
	if key == "" {
		return false
	}
	got, ok := claims[key]
	return ok && got == want
}

// EvaluateConditions applies the claim conditions of ID-042 to verified
// claims, on behalf of a login path that does not provision. ID-043 puts the
// conditions on every authentication, so the console path runs them too.
func (a *OIDCAuth) EvaluateConditions(claims *oidcauth.Claims) error {
	if a == nil || a.Provisioning == nil || claims == nil {
		return nil
	}
	return a.Provisioning.EvaluateConditions(flattenClaims(claims.Raw))
}

// ClaimGrantsAdmin reports whether the configured admin claim matches
// (ID-043). It is exported because the console login path applies the claim as
// a role grant rather than as the boolean this package used to set, and the
// two paths must agree about what the claim says.
func (a *OIDCAuth) ClaimGrantsAdmin(claims *oidcauth.Claims) bool {
	if a == nil || claims == nil {
		return false
	}
	return isPrincipleAdminEligible(flattenClaims(claims.Raw), a.AdminClaim)
}
