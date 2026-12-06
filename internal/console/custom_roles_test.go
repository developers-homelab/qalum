//go:build integration

package console

import (
	"net/http"
	"net/url"
	"slices"
	"testing"

	"github.com/developers-homelab/qalum/internal/identity"
)

// custom_roles_test.go covers custom roles over the console API (roles:write):
// create, rename or redescribe, delete; a built-in role is neither changed nor
// deleted, and deleting a role cannot leave nobody able to assign roles.

func roleIn(t *testing.T, body map[string]interface{}, name string) map[string]interface{} {
	t.Helper()
	list, _ := body["roles"].([]interface{})
	for _, x := range list {
		r := x.(map[string]interface{})
		if r["name"] == name {
			return r
		}
	}
	return nil
}

func TestAnAdministratorCreatesACustomRole(t *testing.T) {
	h := newWriteHarness(t)
	_, token := h.admin(t, "root")

	resp := h.do(t, http.MethodPost, PathPrefix+"admin/roles", `{"name":"  auditor  ","description":"reads the trail"}`, withBearer(token))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d, want 201", resp.StatusCode)
	}
	role, _ := decode(t, resp)["role"].(map[string]interface{})
	if role["name"] != "auditor" || role["builtin"] != false || role["description"] != "reads the trail" ||
		len(role["permissions"].([]interface{})) != 0 || role["user_count"] != float64(0) {
		t.Errorf("created = %v, want a trimmed, empty custom role", role)
	}
	if r := roleIn(t, decode(t, h.get(t, PathPrefix+"admin/roles", withBearer(token))), "auditor"); r == nil {
		t.Error("the role list does not show the new role")
	}
	if ev := h.lastEvent(t, auditRoleCreated); ev.detail["role"] != "auditor" {
		t.Errorf("audit = %+v", ev)
	}

	for body, want := range map[string]int{
		`{"name":"Auditor"}`:          http.StatusConflict,   // taken, whatever the case
		`{"name":"ADMIN"}`:            http.StatusConflict,   // a built-in name too
		`{"name":"   "}`:              http.StatusBadRequest, // blank
		`{}`:                          http.StatusBadRequest, // missing
		`{"name":"x","builtin":true}`: http.StatusBadRequest, // nobody makes a built-in role
	} {
		if resp := h.do(t, http.MethodPost, PathPrefix+"admin/roles", body, withBearer(token)); resp.StatusCode != want {
			t.Errorf("create %s = %d, want %d", body, resp.StatusCode, want)
		}
	}
}

func TestManagingRolesNeedsRolesWrite(t *testing.T) {
	h := newWriteHarness(t)
	_, root := h.admin(t, "root")
	alice := h.account(t, "alice", "correct-horse-battery-staple")
	h.do(t, http.MethodPost, PathPrefix+"admin/roles", `{"name":"ops"}`, withBearer(root))
	// alice may see and assign roles, but not manage them.
	h.do(t, http.MethodPut, PathPrefix+"admin/permission-grants?provider=user&key="+alice.ID,
		`{"permissions":[{"name":"roles:assign","granted":true}]}`, withBearer(root))
	token := h.tokenFor(t, "alice")

	if resp := h.get(t, PathPrefix+"admin/roles", withBearer(token)); resp.StatusCode != http.StatusOK {
		t.Errorf("list with roles:assign = %d, want 200", resp.StatusCode)
	}
	for _, c := range []struct{ method, path, body string }{
		{http.MethodPost, "admin/roles", `{"name":"mine"}`},
		{http.MethodPatch, "admin/roles/ops", `{"name":"theirs"}`},
		{http.MethodDelete, "admin/roles/ops", ""},
	} {
		if resp := h.do(t, c.method, PathPrefix+c.path, c.body, withBearer(token)); resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s %s without roles:write = %d, want 403", c.method, c.path, resp.StatusCode)
		}
	}
}

func TestRenamingARoleKeepsItsHoldersAndPermissions(t *testing.T) {
	h := newWriteHarness(t)
	_, root := h.admin(t, "root")
	alice := h.account(t, "alice", "correct-horse-battery-staple")
	h.do(t, http.MethodPost, PathPrefix+"admin/roles", `{"name":"ops"}`, withBearer(root))
	h.do(t, http.MethodPut, PathPrefix+"admin/permission-grants?provider=role&key=ops",
		`{"permissions":[{"name":"audit:read","granted":true}]}`, withBearer(root))
	h.do(t, http.MethodPost, PathPrefix+"admin/users/"+alice.ID+"/roles", `{"role":"ops"}`, withBearer(root))

	resp := h.do(t, http.MethodPatch, PathPrefix+"admin/roles/ops", `{"name":"operators","description":"on call"}`, withBearer(root))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rename = %d, want 200", resp.StatusCode)
	}
	role, _ := decode(t, resp)["role"].(map[string]interface{})
	if role["name"] != "operators" || role["description"] != "on call" || role["user_count"] != float64(1) ||
		!containsString(role["permissions"].([]interface{}), "audit:read") {
		t.Errorf("renamed = %v", role)
	}
	if roles := h.rolesOf(t, alice.ID); !slices.Contains(roles, "operators") || slices.Contains(roles, "ops") {
		t.Errorf("alice's roles = %v, want operators", roles)
	}
	aliceToken := h.tokenFor(t, "alice")
	me := decode(t, h.get(t, PathPrefix+"me", withBearer(aliceToken)))
	if perms, _ := me["permissions"].([]interface{}); !containsString(perms, "audit:read") {
		t.Errorf("/me permissions = %v, want audit:read through the renamed role", perms)
	}
	if ev := h.lastEvent(t, auditRoleUpdated); ev.detail["role"] != "ops" || ev.detail["new_name"] != "operators" {
		t.Errorf("audit = %+v", ev)
	}

	// Only the description: the name stays.
	resp = h.do(t, http.MethodPatch, PathPrefix+"admin/roles/operators", `{"description":"rota"}`, withBearer(root))
	if role, _ := decode(t, resp)["role"].(map[string]interface{}); role["name"] != "operators" || role["description"] != "rota" {
		t.Errorf("description change = %v", role)
	}
	if resp := h.do(t, http.MethodPatch, PathPrefix+"admin/roles/operators", `{"name":"USER"}`, withBearer(root)); resp.StatusCode != http.StatusConflict {
		t.Errorf("rename onto a built-in name = %d, want 409", resp.StatusCode)
	}
	if resp := h.do(t, http.MethodPatch, PathPrefix+"admin/roles/nobody", `{"name":"x"}`, withBearer(root)); resp.StatusCode != http.StatusNotFound {
		t.Errorf("rename of a missing role = %d, want 404", resp.StatusCode)
	}
}

func TestABuiltinRoleCannotBeChangedOrDeleted(t *testing.T) {
	h := newWriteHarness(t)
	_, root := h.admin(t, "root")
	for _, name := range []string{identity.RoleAdmin, identity.RoleUser} {
		path := PathPrefix + "admin/roles/" + url.PathEscape(name)
		if resp := h.do(t, http.MethodPatch, path, `{"name":"renamed"}`, withBearer(root)); resp.StatusCode != http.StatusConflict {
			t.Errorf("rename %s = %d, want 409", name, resp.StatusCode)
		}
		if resp := h.do(t, http.MethodPatch, path, `{"description":"x"}`, withBearer(root)); resp.StatusCode != http.StatusConflict {
			t.Errorf("redescribe %s = %d, want 409", name, resp.StatusCode)
		}
		if resp := h.do(t, http.MethodDelete, path, "", withBearer(root)); resp.StatusCode != http.StatusConflict {
			t.Errorf("delete %s = %d, want 409", name, resp.StatusCode)
		}
		if r := roleIn(t, decode(t, h.get(t, PathPrefix+"admin/roles", withBearer(root))), name); r == nil || r["builtin"] != true {
			t.Errorf("%s after the refusals = %v", name, r)
		}
	}
}

func TestDeletingARoleTakesItFromItsHolders(t *testing.T) {
	h := newWriteHarness(t)
	_, root := h.admin(t, "root")
	alice := h.account(t, "alice", "correct-horse-battery-staple")
	h.do(t, http.MethodPost, PathPrefix+"admin/roles", `{"name":"ops"}`, withBearer(root))
	h.do(t, http.MethodPut, PathPrefix+"admin/permission-grants?provider=role&key=ops",
		`{"permissions":[{"name":"audit:read","granted":true}]}`, withBearer(root))
	h.do(t, http.MethodPost, PathPrefix+"admin/users/"+alice.ID+"/roles", `{"role":"ops"}`, withBearer(root))
	aliceToken := h.tokenFor(t, "alice")

	resp := h.do(t, http.MethodDelete, PathPrefix+"admin/roles/ops", "", withBearer(root))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete = %d, want 200", resp.StatusCode)
	}
	if roleIn(t, decode(t, h.get(t, PathPrefix+"admin/roles", withBearer(root))), "ops") != nil {
		t.Error("the deleted role is still listed")
	}
	if roles := h.rolesOf(t, alice.ID); slices.Contains(roles, "ops") {
		t.Errorf("alice still holds the deleted role: %v", roles)
	}
	if resp := h.get(t, PathPrefix+"admin/audit/events", withBearer(aliceToken)); resp.StatusCode != http.StatusForbidden {
		t.Errorf("audit after the role is gone = %d, want 403", resp.StatusCode)
	}
	if ev := h.lastEvent(t, auditRoleDeleted); ev.detail["role"] != "ops" {
		t.Errorf("audit = %+v", ev)
	}
	if resp := h.do(t, http.MethodDelete, PathPrefix+"admin/roles/ops", "", withBearer(root)); resp.StatusCode != http.StatusNotFound {
		t.Errorf("deleting it again = %d, want 404", resp.StatusCode)
	}
}

func TestTheRoleThatAloneLetsAnyoneAssignRolesIsNotDeleted(t *testing.T) {
	// CN-024: root holds roles:assign only through the custom role once the
	// admin role has lost it. Deleting that role would leave nobody able to
	// assign a role again.
	h := newWriteHarness(t)
	root, token := h.admin(t, "root")
	h.do(t, http.MethodPost, PathPrefix+"admin/roles", `{"name":"assigners"}`, withBearer(token))
	h.do(t, http.MethodPut, PathPrefix+"admin/permission-grants?provider=role&key=assigners",
		`{"permissions":[{"name":"roles:assign","granted":true},{"name":"roles:write","granted":true}]}`, withBearer(token))
	h.do(t, http.MethodPost, PathPrefix+"admin/users/"+root.ID+"/roles", `{"role":"assigners"}`, withBearer(token))
	if resp := h.do(t, http.MethodPut, PathPrefix+"admin/permission-grants?provider=role&key=admin",
		`{"permissions":[{"name":"roles:assign","granted":false}]}`, withBearer(token)); resp.StatusCode != http.StatusOK {
		t.Fatalf("revoking roles:assign from admin = %d", resp.StatusCode)
	}

	if resp := h.do(t, http.MethodDelete, PathPrefix+"admin/roles/assigners", "", withBearer(token)); resp.StatusCode != http.StatusConflict {
		t.Fatalf("deleting the last way to roles:assign = %d, want 409", resp.StatusCode)
	}
	if !slices.Contains(h.rolesOf(t, root.ID), "assigners") {
		t.Error("the refused delete took the role anyway")
	}
}
