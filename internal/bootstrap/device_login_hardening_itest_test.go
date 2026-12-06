//go:build integration

package bootstrap

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/developers-homelab/qalum/internal/identity"
)

// device_login_hardening_itest_test.go drives AUTH-025..AUTH-027 through the
// real wiring: what the approval page is told, an account that asks for a
// confirmation code, and that the code belongs to device-key login alone.

// session sends a console request with a browser session's token and a JSON
// body.
func (c *liveConsole) session(t *testing.T, method, path string, body any) (*http.Response, map[string]any) {
	t.Helper()
	return c.sessionAs(t, c.token, method, path, body)
}

// sessionAs is session for another account's token.
func (c *liveConsole) sessionAs(t *testing.T, token, method, path string, body any) (*http.Response, map[string]any) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.base+path, rdr)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = c.host
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return resp, out
}

// cli sends an unauthenticated device-key request the way `qalum login`
// does.
func (c *liveConsole) cli(t *testing.T, path string, body any) (*http.Response, map[string]any) {
	t.Helper()
	resp, raw := c.do(t, http.MethodPost, path, c.host, body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return resp, out
}

func TestTheApprovalPageIsToldWhereTheLoginRanAndWhereTheViewerIs(t *testing.T) {
	// AUTH-025. Both addresses come from the same resolver, so the page can
	// compare them; here both are the loopback the test runs on.
	c := startLiveConsole(t, nil)
	handle, _ := registerAsTheCLI(t, c.liveServer, "laptop")

	resp, body := c.session(t, http.MethodGet, consoleAPI+"device/pending/"+handle, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pending = %d %v", resp.StatusCode, body)
	}
	p, _ := body["pending"].(map[string]any)
	if p["client_address"] != "127.0.0.1" || p["viewer_address"] != "127.0.0.1" {
		t.Errorf("addresses = %v / %v, want the loopback the login and the viewer came from",
			p["client_address"], p["viewer_address"])
	}
	if p["confirmation_required"] != false || p["status"] != "pending" {
		t.Errorf("pending = %v, want status pending and no confirmation for an account that did not ask", p)
	}
}

func TestAnAccountThatAsksForACodeFinishesTheLoginOnlyWithIt(t *testing.T) {
	// AUTH-026 end to end: setting, approval, poll, confirm, and the key the
	// owner then sees, carrying where it came from (AUTH-027).
	c := startLiveConsole(t, nil)
	if resp, body := turnTheCodeOn(t, c); resp.StatusCode != http.StatusOK {
		t.Fatalf("turning the code on = %d %v", resp.StatusCode, body)
	}
	if got := theCodeSetting(t, c); got != "true" {
		t.Fatalf("the setting reads back as %q", got)
	}

	handle, _ := registerAsTheCLI(t, c.liveServer, "laptop")
	_, body := c.session(t, http.MethodGet, consoleAPI+"device/pending/"+handle, nil)
	if p, _ := body["pending"].(map[string]any); p["confirmation_required"] != true {
		t.Fatalf("the page was not told approval will ask for a code: %v", body)
	}

	resp, body := c.session(t, http.MethodPost, consoleAPI+"device/pending/"+handle+"/approve", nil)
	code, _ := body["confirmation_code"].(string)
	if resp.StatusCode != http.StatusOK || len(code) != 9 || body["device_key"] != nil {
		t.Fatalf("approve = %d %v, want a XXXX-XXXX code and no key", resp.StatusCode, body)
	}

	_, polled := c.cli(t, "/v1/auth/devicekey/poll", map[string]string{"handle": handle})
	if polled["status"] != "awaiting_confirmation" {
		t.Fatalf("poll = %v, want awaiting_confirmation", polled)
	}
	// The approver can still see it, to cancel after a reload; the code is
	// not in it.
	resp, body = c.session(t, http.MethodGet, consoleAPI+"device/pending/"+handle, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the approver lost sight of the registration awaiting its code: %d", resp.StatusCode)
	}
	if raw, _ := json.Marshal(body); bytes.Contains(raw, []byte(code)) {
		t.Fatal("the code is shown again; it is not stored and must not be")
	}

	resp, confirmed := c.cli(t, "/v1/auth/devicekey/confirm", map[string]string{"handle": handle, "code": code})
	keyID, _ := confirmed["key_id"].(string)
	if resp.StatusCode != http.StatusOK || keyID == "" {
		t.Fatalf("confirm = %d %v", resp.StatusCode, confirmed)
	}

	_, keys := c.session(t, http.MethodGet, consoleAPI+"me/devicekeys", nil)
	list, _ := keys["device_keys"].([]any)
	found := false
	for _, k := range list {
		m, _ := k.(map[string]any)
		if m["id"] == keyID {
			found = true
			if m["registered_from"] != "127.0.0.1" {
				t.Errorf("the key's registered_from = %v, want 127.0.0.1", m["registered_from"])
			}
		}
	}
	if !found {
		t.Fatalf("the confirmed key %s is not in the owner's list: %v", keyID, keys)
	}
}

func TestTheApproverCanCancelWhileTheCodeIsOutstanding(t *testing.T) {
	c := startLiveConsole(t, nil)
	turnTheCodeOn(t, c)
	handle, _ := registerAsTheCLI(t, c.liveServer, "laptop")
	c.session(t, http.MethodPost, consoleAPI+"device/pending/"+handle+"/approve", nil)

	resp, body := c.session(t, http.MethodPost, consoleAPI+"device/pending/"+handle+"/reject", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cancel = %d %v", resp.StatusCode, body)
	}
	_, polled := c.cli(t, "/v1/auth/devicekey/poll", map[string]string{"handle": handle})
	if polled["status"] != "rejected" {
		t.Errorf("poll after cancel = %v, want rejected", polled)
	}
}

func TestADeviceKeyCannotTurnTheCodeOffForItsAccount(t *testing.T) {
	// The setting guards device keys; a device key that could switch it off
	// would be guarding itself.
	a := newAdminClient(t, identity.RoleUser)
	resp, body := a.do(http.MethodPut, consoleAPI+"settings?scope=user")
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("a signed PUT = %d (%s), want 403", resp.StatusCode, body)
	}
}

func TestTheConfirmationCodeIsNotAskedOfAnAPIKey(t *testing.T) {
	// An API key is made by its owner in the console (AUTH-004): nobody else
	// is asked to approve it, so there is nothing for a code to confirm.
	c := startLiveConsole(t, nil)
	turnTheCodeOn(t, c)

	resp, body := c.session(t, http.MethodPost, consoleAPI+"me/apikeys", map[string]string{"label": "ci"})
	secret, _ := body["secret"].(string)
	if resp.StatusCode != http.StatusCreated || secret == "" {
		t.Fatalf("creating an API key with the code turned on = %d %v", resp.StatusCode, body)
	}
	if _, err := c.deps.TunnelAuth.AuthenticateAPIKey(context.Background(), secret); err != nil {
		t.Fatalf("the API key does not open a channel: %v", err)
	}
}

func TestADeviceKeyCannotApproveOrRegisterOtherKeys(t *testing.T) {
	// One phished key must not be able to mint more: approving logins and
	// pasting in keys is for a person at a browser.
	a := newAdminClient(t, identity.RoleUser)
	handle, _ := registerAsTheCLI(t, a.ls, "second-box")
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, consoleAPI + "device/pending/" + handle},
		{http.MethodPost, consoleAPI + "device/pending/" + handle + "/approve"},
		{http.MethodPost, consoleAPI + "device/pending/" + handle + "/reject"},
		{http.MethodPost, consoleAPI + "device/manual"},
	} {
		if resp, body := a.do(tc.method, tc.path); resp.StatusCode != http.StatusForbidden {
			t.Errorf("signed %s %s = %d (%s), want 403", tc.method, tc.path, resp.StatusCode, body)
		}
	}
}

func TestAnEmptySettingsBodyDoesNotTurnTheCodeOff(t *testing.T) {
	c := startLiveConsole(t, nil)
	turnTheCodeOn(t, c)
	// A batch names only what it changes: an empty one changes nothing.
	for _, body := range []any{map[string]any{}, map[string]any{"values": map[string]any{}}} {
		if resp, _ := c.session(t, http.MethodPut, consoleAPI+"settings?scope=user", body); resp.StatusCode != http.StatusOK {
			t.Fatalf("PUT %v = %d, want 200", body, resp.StatusCode)
		}
	}
	if got := theCodeSetting(t, c); got != "true" {
		t.Fatalf("the setting is %q after an empty PUT; it must still be on", got)
	}
}

// turnTheCodeOn turns AUTH-026's confirmation code on for the console's own
// account, through the personal settings (DESIGN.qalum-settings.md).
func turnTheCodeOn(t *testing.T, c *liveConsole) (*http.Response, map[string]any) {
	t.Helper()
	return c.session(t, http.MethodPut, consoleAPI+"settings?scope=user",
		map[string]any{"values": map[string]any{"identity.deviceLoginConfirmation": "true"}})
}

// theCodeSetting reads the account's confirmation setting back.
func theCodeSetting(t *testing.T, c *liveConsole) string {
	t.Helper()
	_, body := c.session(t, http.MethodGet, consoleAPI+"settings?scope=user", nil)
	list, _ := body["settings"].([]any)
	for _, x := range list {
		if m, _ := x.(map[string]any); m["name"] == "identity.deviceLoginConfirmation" {
			v, _ := m["value"].(string)
			return v
		}
	}
	return ""
}
