package identity

import (
	"testing"
)

func TestClaimConditionsEvaluatedEveryAuth(t *testing.T) {
	// ID-043: a user who leaves the domain must lose access without admin.
	auth := &OIDCAuth{Provisioning: NewProvisioningService(ProvisioningConfig{
		ClaimMapping: map[string]string{"hd": "example.com"},
	})}
	// In the domain: let in.
	if err := auth.EvaluateConditions(claimsFor("https://idp", "sub1", map[string]interface{}{"hd": "example.com"})); err != nil {
		t.Fatalf("in the domain: %v", err)
	}
	// Left the domain (hd now "other.com"): refused, on the same account.
	if err := auth.EvaluateConditions(claimsFor("https://idp", "sub1", map[string]interface{}{"hd": "other.com"})); err == nil {
		t.Fatal("a claim condition failed but the sign-in was accepted (ID-043)")
	}
}

func TestClaimConditionMissingKeyRefuses(t *testing.T) {
	svc := NewProvisioningService(ProvisioningConfig{ClaimMapping: map[string]string{"hd": "example.com"}})
	if err := svc.EvaluateConditions(map[string]string{}); err == nil {
		t.Fatal("missing claim key accepted (ID-042)")
	}
}

func TestNoClaimConditionsLetEveryoneIn(t *testing.T) {
	svc := NewProvisioningService(ProvisioningConfig{})
	if err := svc.EvaluateConditions(map[string]string{"hd": "anything"}); err != nil {
		t.Fatalf("no conditions configured, but refused: %v", err)
	}
}

func TestTheAdminClaimGrantsAdminOnlyWhenItMatches(t *testing.T) {
	auth := &OIDCAuth{AdminClaim: [2]string{"qalum_admin", "true"}}
	if !auth.ClaimGrantsAdmin(claimsFor("https://idp", "sub1", map[string]interface{}{"qalum_admin": "true"})) {
		t.Error("the matching admin claim did not grant admin (ID-043)")
	}
	if auth.ClaimGrantsAdmin(claimsFor("https://idp", "sub1", map[string]interface{}{"qalum_admin": "false"})) {
		t.Error("a non-matching admin claim granted admin")
	}
	if (&OIDCAuth{}).ClaimGrantsAdmin(claimsFor("https://idp", "sub1", map[string]interface{}{"qalum_admin": "true"})) {
		t.Error("admin granted with no admin claim configured")
	}
}
