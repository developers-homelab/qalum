package identity

import (
	"testing"

	"github.com/developers-homelab/qalum/internal/server/oidcauth"
)

// oidc_auth_test.go covers what the console sign-in asks of verified OIDC
// claims: the conditions of ID-042/ID-043 and the admin claim.

func claimsFor(issuer, subject string, raw map[string]interface{}) *oidcauth.Claims {
	if raw == nil {
		raw = map[string]interface{}{}
	}
	return &oidcauth.Claims{
		Issuer:        issuer,
		Subject:       subject,
		Email:         "dev@example.com",
		EmailVerified: true,
		Name:          "Dev User",
		Raw:           raw,
	}
}

// --- flattenClaims ---

func TestFlattenClaimsHandlesStringsAndBools(t *testing.T) {
	got := flattenClaims(map[string]interface{}{
		"hd":             "example.com",
		"email_verified": true,
		"suspended":      false,
	})
	for k, want := range map[string]string{
		"hd":             "example.com",
		"email_verified": "true",
		"suspended":      "false",
	} {
		if got[k] != want {
			t.Errorf("claim %q = %q, want %q", k, got[k], want)
		}
	}
}

func TestFlattenClaimsDropsUnrepresentableValues(t *testing.T) {
	// A claim that cannot be rendered as a string must be absent rather than
	// present with an empty value, which would match a condition wanting "".
	got := flattenClaims(map[string]interface{}{
		"groups": []interface{}{"a", "b"},
		"nested": map[string]interface{}{"k": "v"},
		"hd":     "example.com",
	})
	if _, ok := got["groups"]; ok {
		t.Errorf("array claim rendered as %q, want absent", got["groups"])
	}
	if _, ok := got["nested"]; ok {
		t.Errorf("object claim rendered as %q, want absent", got["nested"])
	}
	if got["hd"] != "example.com" {
		t.Errorf("hd = %q, want example.com", got["hd"])
	}
}

func TestFlattenClaimsOnEmptyInput(t *testing.T) {
	if got := flattenClaims(nil); len(got) != 0 {
		t.Fatalf("flattenClaims(nil) = %v, want empty", got)
	}
}

// --- isPrincipleAdminEligible ---

func TestIsPrincipleAdminEligible(t *testing.T) {
	claims := map[string]string{"qalum_admin": "true", "hd": "example.com"}
	for name, tc := range map[string]struct {
		admin [2]string
		want  bool
	}{
		"match":          {[2]string{"qalum_admin", "true"}, true},
		"value mismatch": {[2]string{"qalum_admin", "false"}, false},
		"missing key":    {[2]string{"absent", "true"}, false},
		"empty key":      {[2]string{"", "true"}, false},
		"unset":          {[2]string{}, false},
	} {
		if got := isPrincipleAdminEligible(claims, tc.admin); got != tc.want {
			t.Errorf("%s: isPrincipleAdminEligible = %v, want %v", name, got, tc.want)
		}
	}
}
