package sqlitestore

import (
	"testing"

	"github.com/developers-homelab/qalum/internal/identity"
)

var _ identity.UserAdminStore = (*PrincipalStore)(nil)

func TestParseProviderRegistrationModeTreatsEmptyAsNoOpinion(t *testing.T) {
	for in, want := range map[string]identity.RegistrationMode{
		"": "", "  ": "", "auto": identity.RegistrationAuto, " Approval ": identity.RegistrationApproval,
		"DISABLED": identity.RegistrationDisabled,
	} {
		got, err := identity.ParseProviderRegistrationMode(in)
		if err != nil || got != want {
			t.Errorf("ParseProviderRegistrationMode(%q) = (%q, %v), want %q", in, got, err, want)
		}
	}
	if _, err := identity.ParseProviderRegistrationMode("yes"); err == nil {
		t.Error("a value that is not a mode was accepted")
	}
}

func TestParseRegistrationModeDefaultsToApproval(t *testing.T) {
	// The documented default (ID-041). `auto` hands a tunnel to anybody with
	// an account at the provider; `disabled` leaves a new colleague with no
	// way through at all.
	got, err := identity.ParseRegistrationMode("")
	if err != nil {
		t.Fatalf("ParseRegistrationMode: %v", err)
	}
	if got != identity.RegistrationApproval {
		t.Errorf("default = %q, want approval", got)
	}
	for _, in := range []string{"auto", "APPROVAL", " disabled "} {
		if _, err := identity.ParseRegistrationMode(in); err != nil {
			t.Errorf("ParseRegistrationMode(%q): %v", in, err)
		}
	}
	if _, err := identity.ParseRegistrationMode("sometimes"); err == nil {
		t.Error("an unknown registration mode was accepted")
	}
}
