package domain_test

import (
	"errors"
	"testing"

	"github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	"github.com/developers-homelab/qalum/internal/server/modules/access/domain"
)

func TestAccountStatusMappingAndLastAdminGuard(t *testing.T) {
	if got := domain.MapStateToStatus("pending"); got != contracts.StatusPendingApproval {
		t.Fatalf("MapStateToStatus(pending) = %q, want pending_approval", got)
	}
	if got := domain.MapStatusToState(contracts.StatusPendingApproval); got != "pending" {
		t.Fatalf("MapStatusToState(pending_approval) = %q, want pending", got)
	}
	if got := domain.RemainingActiveHolders([]string{"u1", "u1"}, "u1"); got != 0 {
		t.Fatalf("RemainingActiveHolders(last) = %d, want 0", got)
	}
	if got := domain.RemainingActiveHolders([]string{"u1", "u2"}, "u1"); got != 1 {
		t.Fatalf("RemainingActiveHolders(two) = %d, want 1", got)
	}
	if err := domain.ValidatePassword("short"); !errors.Is(err, contracts.ErrInvalid) {
		t.Fatalf("ValidatePassword(short) = %v, want ErrInvalid", err)
	}
	if err := domain.ValidatePassword("ValidPass123!"); err != nil {
		t.Fatalf("ValidatePassword(valid) = %v", err)
	}
}

func TestOIDCDualSourceMergeAndLockoutGuard(t *testing.T) {
	merged := domain.MergeOIDCProviders(
		[]contracts.OIDCProviderView{{ID: "corp", Enabled: true}},
		[]contracts.OIDCProviderView{{ID: "corp", Enabled: false}, {ID: "ui1", Enabled: true}},
	)
	if len(merged) != 3 {
		t.Fatalf("merged len = %d, want 3", len(merged))
	}
	if merged[0].Source != contracts.OIDCSourceConfig || merged[0].Editable || !merged[0].Active {
		t.Fatalf("config provider must be read-only and active: %+v", merged[0])
	}
	if merged[1].Source != contracts.OIDCSourceUI || !merged[1].Editable || merged[1].Active || merged[1].InactiveReason != "shadowed_by_config" {
		t.Fatalf("shadowed ui provider must be editable, inactive, and marked shadowed_by_config: %+v", merged[1])
	}
	if merged[2].Source != contracts.OIDCSourceUI || !merged[2].Editable || !merged[2].Active {
		t.Fatalf("ui provider must be editable and active: %+v", merged[2])
	}

	// Disabling the sole enabled provider when local accounts are off triggers ErrOIDCLockout.
	onlyOne := []contracts.OIDCProviderView{{ID: "ui1", Enabled: true}}
	if err := domain.CheckNotLastLoginMethod(false, onlyOne, "ui1", false); !errors.Is(err, contracts.ErrOIDCLockout) {
		t.Fatalf("CheckNotLastLoginMethod(sole, local=false) = %v, want ErrOIDCLockout", err)
	}
	if err := domain.CheckNotLastLoginMethod(true, onlyOne, "ui1", false); err != nil {
		t.Fatalf("CheckNotLastLoginMethod(sole, local=true) = %v, want nil", err)
	}
}

func TestSettingRegistryLookupAndNormalization(t *testing.T) {
	reg := domain.NewSettingRegistry()

	def, idx, ok := reg.Lookup("console.pollInterval")
	if !ok || idx != -1 || !def.Writable() {
		t.Fatalf("console.pollInterval lookup = (%+v, %d, %v)", def, idx, ok)
	}
	if norm, err := def.Normalize("10s"); err != nil || norm != "10s" {
		t.Fatalf("Normalize(10s) = (%q, %v)", norm, err)
	}
	if _, err := def.Normalize("500ms"); !errors.Is(err, contracts.ErrInvalid) {
		t.Fatalf("Normalize(500ms) = %v, want ErrInvalid", err)
	}

	domDef, domIdx, ok := reg.Lookup("domains.0.host")
	if !ok || domIdx != 0 || domDef.List != domain.SettingListDomains {
		t.Fatalf("domains.0.host lookup = (%+v, %d, %v)", domDef, domIdx, ok)
	}

	listenDef, _, ok := reg.Lookup("server.listen")
	if !ok || listenDef.Writable() {
		t.Fatalf("server.listen should be deployment-only, got %+v", listenDef)
	}

	pwDef, _, ok := reg.Lookup("seed.password")
	if !ok || !pwDef.Secret {
		t.Fatalf("seed.password must be secret, got %+v", pwDef)
	}
}
