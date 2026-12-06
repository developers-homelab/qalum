//go:build integration

package console

import (
	"net/http"
	"testing"

	"github.com/developers-homelab/qalum/internal/identity"
)

// permissions_test.go covers what the roles page reads besides the roles:
// the permission definitions (AUTH-074) and how many hold each role.

func TestThePermissionDefinitionsAreListedInOrderWithGroupAndScope(t *testing.T) {
	h := newReadHarness(t)
	_, token := h.admin(t, "root")

	resp := h.get(t, PathPrefix+"admin/permissions", withBearer(token))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("permissions = %d", resp.StatusCode)
	}
	body := decode(t, resp)
	got, _ := body["permissions"].([]interface{})
	defs := identity.PermissionDefinitions()
	if len(got) != len(defs) || body["next_cursor"] != "" {
		t.Fatalf("permissions = %d (cursor %v), want all %d on one page", len(got), body["next_cursor"], len(defs))
	}
	for i, d := range defs {
		p := got[i].(map[string]interface{})
		if p["name"] != string(d.Name) || p["group"] != d.Group || p["scope"] != string(d.Scope) {
			t.Errorf("permission %d = %v, want %s in %s, scope %s", i, p, d.Name, d.Group, d.Scope)
		}
	}

	// CN-044's paging, in definition order rather than by name.
	first := decode(t, h.get(t, PathPrefix+"admin/permissions?limit=5", withBearer(token)))
	page, _ := first["permissions"].([]interface{})
	cursor, _ := first["next_cursor"].(string)
	if len(page) != 5 || cursor == "" {
		t.Fatalf("first page = %d, cursor %q", len(page), cursor)
	}
	second := decode(t, h.get(t, PathPrefix+"admin/permissions?limit=5&cursor="+cursor, withBearer(token)))
	page, _ = second["permissions"].([]interface{})
	if len(page) != 5 || page[0].(map[string]interface{})["name"] != string(defs[5].Name) {
		t.Fatalf("second page starts with %v, want %s", page[0], defs[5].Name)
	}
}

func TestThePermissionDefinitionsNeedRolesAssign(t *testing.T) {
	h := newReadHarness(t)
	h.account(t, "alice", "correct-horse-battery-staple")
	token := h.tokenFor(t, "alice")
	if resp := h.get(t, PathPrefix+"admin/permissions", withBearer(token)); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("permissions as an ordinary user = %d, want 403", resp.StatusCode)
	}
}

func TestEachRoleSaysHowManyHoldIt(t *testing.T) {
	h := newReadHarness(t)
	_, token := h.admin(t, "root")
	h.account(t, "alice", "correct-horse-battery-staple")
	h.account(t, "bob", "correct-horse-battery-staple")

	body := decode(t, h.get(t, PathPrefix+"admin/roles", withBearer(token)))
	counts := map[string]interface{}{}
	roles, _ := body["roles"].([]interface{})
	for _, r := range roles {
		role := r.(map[string]interface{})
		counts[role["name"].(string)] = role["user_count"]
	}
	// root holds admin and user; alice and bob hold user.
	if counts[identity.RoleAdmin] != float64(1) || counts[identity.RoleUser] != float64(3) {
		t.Fatalf("user_count = %v, want admin 1 and user 3", counts)
	}
}
