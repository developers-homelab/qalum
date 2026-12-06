//go:build integration

package console

import (
	"net/http"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/identity"
)

// grants_test.go covers the permission-grant endpoints (AUTH-070), after ABP's
// PermissionAppService: each provider's grants open with its own permission,
// only listed permissions change, nobody grants what they do not hold, and
// the last holder of roles:assign or roles.permissions:write keeps it.

func grantsOf(t *testing.T, body map[string]interface{}) map[string]map[string]interface{} {
	t.Helper()
	out := map[string]map[string]interface{}{}
	list, _ := body["permissions"].([]interface{})
	for _, x := range list {
		p := x.(map[string]interface{})
		out[p["name"].(string)] = p
	}
	return out
}

func TestTheGrantsOfARoleListEveryPermissionWithItsParentAndSource(t *testing.T) {
	h := newWriteHarness(t)
	_, token := h.admin(t, "root")

	resp := h.do(t, http.MethodGet, PathPrefix+"admin/permission-grants?provider=role&key=user", "", withBearer(token))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET grants = %d", resp.StatusCode)
	}
	grants := grantsOf(t, decode(t, resp))
	if len(grants) != len(identity.PermissionDefinitions()) {
		t.Fatalf("listed %d permissions, want %d", len(grants), len(identity.PermissionDefinitions()))
	}
	close := grants[string(identity.PermTunnelsClose)]
	if close["granted"] != true || close["parent"] != string(identity.PermTunnelsRead) || close["editable"] != true {
		t.Errorf("tunnels:close = %v, want granted, under tunnels:read, editable", close)
	}
	by, _ := close["granted_by"].([]interface{})
	if len(by) != 1 || by[0].(map[string]interface{})["provider"] != identity.ProviderRole {
		t.Errorf("tunnels:close granted by %v, want the user role", by)
	}
	if grants[string(identity.PermUsersDelete)]["granted"] != false {
		t.Error("the user role holds users:delete")
	}
}

func TestAPermissionGrantedToAnAccountTakesEffectAndIsAudited(t *testing.T) {
	h := newWriteHarness(t)
	_, token := h.admin(t, "root")
	alice := h.account(t, "alice", "correct-horse-battery-staple")
	aliceToken := h.tokenFor(t, "alice")
	if resp := h.get(t, PathPrefix+"admin/audit/events", withBearer(aliceToken)); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("audit before the grant = %d, want 403", resp.StatusCode)
	}

	resp := h.do(t, http.MethodPut, PathPrefix+"admin/permission-grants?provider=user&key="+alice.ID,
		`{"permissions":[{"name":"audit:read","granted":true}]}`, withBearer(token))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT grants = %d", resp.StatusCode)
	}
	grants := grantsOf(t, decode(t, resp))
	if grants[string(identity.PermAuditRead)]["granted"] != true {
		t.Fatalf("audit:read = %v after the grant", grants[string(identity.PermAuditRead)])
	}
	// The account's roles show where its other permissions come from.
	by, _ := grants[string(identity.PermTunnelsRead)]["granted_by"].([]interface{})
	if len(by) != 1 || by[0].(map[string]interface{})["key"] != identity.RoleUser {
		t.Errorf("tunnels:read granted by %v, want the user role", by)
	}

	me := decode(t, h.get(t, PathPrefix+"me", withBearer(aliceToken)))
	if perms, _ := me["permissions"].([]interface{}); !containsString(perms, "audit:read") {
		t.Errorf("/me permissions = %v, want audit:read without a new token", perms)
	}
	if ev := h.lastEvent(t, auditPermissionGranted); ev.principalID != alice.ID ||
		ev.detail["permission"] != "audit:read" || ev.detail["provider"] != identity.ProviderUser {
		t.Errorf("audit = %+v", ev)
	}

	// Revoking it takes it away again, and revoking what is not held writes
	// nothing.
	h.do(t, http.MethodPut, PathPrefix+"admin/permission-grants?provider=user&key="+alice.ID,
		`{"permissions":[{"name":"audit:read","granted":false},{"name":"audit:export","granted":false}]}`, withBearer(token))
	if h.audit.countOf(auditPermissionRevoked) != 1 {
		t.Errorf("revoked events = %d, want 1", h.audit.countOf(auditPermissionRevoked))
	}
	if resp := h.get(t, PathPrefix+"admin/audit/events", withBearer(aliceToken)); resp.StatusCode != http.StatusForbidden {
		t.Errorf("audit after the revoke = %d, want 403", resp.StatusCode)
	}
}

func TestEachProvidersGrantsNeedItsOwnPermission(t *testing.T) {
	h := newWriteHarness(t)
	_, token := h.admin(t, "root")
	alice := h.account(t, "alice", "correct-horse-battery-staple")
	// alice may manage accounts' grants but not roles'.
	h.do(t, http.MethodPut, PathPrefix+"admin/permission-grants?provider=user&key="+alice.ID,
		`{"permissions":[{"name":"users:read","granted":true},{"name":"users.permissions:write","granted":true}]}`, withBearer(token))
	aliceToken := h.tokenFor(t, "alice")

	if resp := h.do(t, http.MethodGet, PathPrefix+"admin/permission-grants?provider=role&key=user", "", withBearer(aliceToken)); resp.StatusCode != http.StatusForbidden {
		t.Errorf("role grants without roles.permissions:write = %d, want 403", resp.StatusCode)
	}
	if resp := h.do(t, http.MethodGet, PathPrefix+"admin/permission-grants?provider=user&key="+alice.ID, "", withBearer(aliceToken)); resp.StatusCode != http.StatusOK {
		t.Errorf("account grants with users.permissions:write = %d, want 200", resp.StatusCode)
	}
	bob := h.account(t, "bob", "correct-horse-battery-staple")
	// alice cannot hand out audit:read, which she does not hold: it is left
	// out, and what she holds goes through.
	resp := h.do(t, http.MethodPut, PathPrefix+"admin/permission-grants?provider=user&key="+bob.ID,
		`{"permissions":[{"name":"audit:read","granted":true},{"name":"users:read","granted":true}]}`, withBearer(aliceToken))
	grants := grantsOf(t, decode(t, resp))
	if grants[string(identity.PermAuditRead)]["granted"] != false || grants[string(identity.PermUsersRead)]["granted"] != true {
		t.Errorf("bob's audit:read = %v, users:read = %v; want only users:read granted",
			grants[string(identity.PermAuditRead)]["granted"], grants[string(identity.PermUsersRead)]["granted"])
	}
	if grants[string(identity.PermAuditRead)]["editable"] != false {
		t.Error("audit:read is editable for a caller who does not hold it")
	}

	for _, q := range []string{"provider=team&key=x", "provider=role&key=nope", "provider=user&key="} {
		resp := h.do(t, http.MethodGet, PathPrefix+"admin/permission-grants?"+q, "", withBearer(token))
		if resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusNotFound {
			t.Errorf("GET ?%s = %d, want 400 or 404", q, resp.StatusCode)
		}
	}
}

func TestTheLastHolderOfTheGuardedPermissionsKeepsThem(t *testing.T) {
	h := newWriteHarness(t)
	root, token := h.admin(t, "root")

	for _, perm := range []string{"roles:assign", "roles.permissions:write"} {
		resp := h.do(t, http.MethodPut, PathPrefix+"admin/permission-grants?provider=role&key=admin",
			`{"permissions":[{"name":"`+perm+`","granted":false}]}`, withBearer(token))
		if resp.StatusCode != http.StatusConflict {
			t.Fatalf("revoking %s from the only admin's role = %d, want 409", perm, resp.StatusCode)
		}
		if msg, _ := decode(t, resp)["message"].(string); !strings.Contains(msg, perm) {
			t.Errorf("409 message %q does not name %s", msg, perm)
		}
	}
	// With the permission also granted straight to the account, the role's
	// grant can go: somebody still holds it.
	h.do(t, http.MethodPut, PathPrefix+"admin/permission-grants?provider=user&key="+root.ID,
		`{"permissions":[{"name":"roles:assign","granted":true}]}`, withBearer(token))
	resp := h.do(t, http.MethodPut, PathPrefix+"admin/permission-grants?provider=role&key=admin",
		`{"permissions":[{"name":"roles:assign","granted":false}]}`, withBearer(token))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("revoking roles:assign from the role once the account holds it = %d, want 200", resp.StatusCode)
	}
}

func containsString(xs []interface{}, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}
