package sqlitestore

import (
	"testing"

	"github.com/developers-homelab/qalum/internal/identity"
)

// --- the .any semantics (AUTH-073) ---

func TestAllowsSeparatesOwnRowsFromOtherPeoples(t *testing.T) {
	own := identity.PermissionSet{identity.PermTunnelsClose: true}
	any := identity.PermissionSet{identity.PermTunnelsCloseAny: true}

	cases := []struct {
		name  string
		set   identity.PermissionSet
		actor string
		owner string
		want  bool
	}{
		{"own permission, own row", own, "a", "a", true},
		{"own permission, someone else's row", own, "a", "b", false},
		{"any permission, someone else's row", any, "a", "b", true},
		{"any permission also covers your own row", any, "a", "a", true},
		{"nothing at all", identity.PermissionSet{}, "a", "a", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.set.Allows(identity.PermTunnelsClose, tc.actor, tc.owner); got != tc.want {
				t.Errorf("Allows = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestAnyOfAnAnyPermissionIsItself(t *testing.T) {
	if got := identity.PermTunnelsCloseAny.Any(); got != identity.PermTunnelsCloseAny {
		t.Errorf("Any() = %q, want %q", got, identity.PermTunnelsCloseAny)
	}
}
