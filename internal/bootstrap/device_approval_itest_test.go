//go:build integration

package bootstrap

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/identity"
)

// device_approval_itest_test.go keeps a pending device-key registration with
// the person whose machine opened it.
//
// The registration endpoint takes no credential, so until approval the only
// thing tying a pending key to a person is the login URL its machine printed.
// The handle in that URL is also what approves it: shown to every signed-in
// user, it hands any of them a stranger's machine to approve into their own
// account, or to reject.

// registerAsTheCLI opens a registration the way `qalum login` does and
// returns its handle.
func registerAsTheCLI(t *testing.T, ls *liveServer, hostname string) (handle, fingerprint string) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	payload, _ := json.Marshal(map[string]string{
		"public_key": base64.RawURLEncoding.EncodeToString(pub),
		"hostname":   hostname,
	})
	req, err := http.NewRequest(http.MethodPost, ls.base+"/v1/auth/devicekey/register", bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Host = ls.host
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("register = %d (%s)", resp.StatusCode, raw)
	}
	var reg struct {
		Handle      string `json:"handle"`
		Fingerprint string `json:"fingerprint"`
	}
	if err := json.Unmarshal(raw, &reg); err != nil || reg.Handle == "" {
		t.Fatalf("register returned no handle: %v (%s)", err, raw)
	}
	return reg.Handle, reg.Fingerprint
}

func TestAPendingRegistrationIsNotShownToSomeoneWithoutItsURL(t *testing.T) {
	// AUTH-023: a user approves a device key for their own machine. Bob is
	// signed in to the console; Alice's machine is waiting on a URL only
	// Alice has.
	bob := startLiveConsole(t, nil)
	handle, fingerprint := registerAsTheCLI(t, bob.liveServer, "alice-laptop")

	resp, body := bob.authed(t, http.MethodGet, "/v1/console/device/pending", bob.token)
	for _, leak := range []string{handle, fingerprint, "alice-laptop"} {
		if strings.Contains(string(body), leak) {
			t.Errorf("Bob, holding no login URL, was shown %q of Alice's registration: %d (%s)",
				leak, resp.StatusCode, body)
		}
	}

	// The URL Alice's machine printed still reaches its registration.
	resp, body = bob.authed(t, http.MethodGet, "/v1/console/device/pending/"+handle, bob.token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the registration named by the login URL = %d (%s)", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), fingerprint) {
		t.Errorf("the registration named by the login URL does not carry its fingerprint: %s", body)
	}
}

// signInAs creates a local account, leaves it holding exactly roles, and
// returns a console session for it.
func (c *liveConsole) signInAs(t *testing.T, username string, roles ...string) string {
	t.Helper()
	ctx := context.Background()
	const password = "correct-horse-battery-staple"
	p, err := c.deps.LocalAccounts.CreateOrUpdateAccount(ctx, username, password, username)
	if err != nil {
		t.Fatalf("create %s: %v", username, err)
	}
	held, err := c.deps.Roles.RolesOf(ctx, p.ID)
	if err != nil {
		t.Fatalf("RolesOf: %v", err)
	}
	for _, r := range held {
		if !slices.Contains(roles, r) {
			if err := c.deps.Roles.RevokeRole(ctx, p.ID, r); err != nil {
				t.Fatalf("RevokeRole %s: %v", r, err)
			}
		}
	}
	for _, r := range roles {
		if err := c.deps.Roles.GrantRole(ctx, p.ID, r, ""); err != nil {
			t.Fatalf("GrantRole %s: %v", r, err)
		}
	}
	_, body := c.do(t, http.MethodPost, consoleAPI+"auth/login", c.host,
		map[string]string{"username": username, "password": password})
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.AccessToken == "" {
		t.Fatalf("login as %s: %v (%s)", username, err, body)
	}
	return out.AccessToken
}

func TestAnAccountWithoutDevicekeysCreateCannotMakeADeviceKey(t *testing.T) {
	// Approving a login and pasting a key in both make a credential, so they
	// need devicekeys:create the way making an API key needs apikeys:create.
	// An account an administrator has stripped of every role still has a
	// session; that alone must not be enough to mint a key.
	c := startLiveConsole(t, nil)
	token := c.signInAs(t, "stripped")
	handle, _ := registerAsTheCLI(t, c.liveServer, "laptop")
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}

	for _, tc := range []struct {
		path string
		body any
	}{
		{consoleAPI + "device/pending/" + handle + "/approve", nil},
		{consoleAPI + "device/manual", map[string]string{
			"public_key": base64.RawURLEncoding.EncodeToString(pub), "hostname": "pasted",
		}},
	} {
		resp, body := c.sessionAs(t, token, http.MethodPost, tc.path, tc.body)
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("POST %s without devicekeys:create = %d %v, want 403", tc.path, resp.StatusCode, body)
		}
		if msg, _ := body["message"].(string); !strings.Contains(msg, "devicekeys:create") {
			t.Errorf("POST %s: the refusal does not name the permission to grant: %v", tc.path, body)
		}
	}
	if _, polled := c.cli(t, "/v1/auth/devicekey/poll", map[string]string{"handle": handle}); polled["status"] != "pending" {
		t.Errorf("poll after a refused approval = %v, want it still pending", polled)
	}
	key, err := c.deps.DeviceLogin.Keys.DeviceKeyByPublicKey(context.Background(), pub)
	if err == nil {
		t.Errorf("the refused paste left a key behind: %s", key.ID)
	}

	// Looking and saying no make nothing, so the session is still enough.
	if resp, body := c.sessionAs(t, token, http.MethodGet, consoleAPI+"device/pending/"+handle, nil); resp.StatusCode != http.StatusOK {
		t.Errorf("reading the registration = %d %v, want 200", resp.StatusCode, body)
	}
	if resp, body := c.sessionAs(t, token, http.MethodPost, consoleAPI+"device/pending/"+handle+"/reject", nil); resp.StatusCode != http.StatusOK {
		t.Errorf("rejecting the registration = %d %v, want 200", resp.StatusCode, body)
	}
}

func TestAnOrdinaryUserStillApprovesTheirOwnLogin(t *testing.T) {
	// The control for the test above: the shipped `user` role carries
	// devicekeys:create, so nothing changes for an account that holds it.
	c := startLiveConsole(t, nil)
	token := c.signInAs(t, "deckhand", identity.RoleUser)
	handle, _ := registerAsTheCLI(t, c.liveServer, "laptop")

	resp, body := c.sessionAs(t, token, http.MethodPost, consoleAPI+"device/pending/"+handle+"/approve", nil)
	if resp.StatusCode != http.StatusOK || body["device_key"] == nil {
		t.Fatalf("a user approving their own login = %d %v, want 200 and a key", resp.StatusCode, body)
	}
}

func TestAnUnknownHandleNamesNoRegistration(t *testing.T) {
	bob := startLiveConsole(t, nil)
	registerAsTheCLI(t, bob.liveServer, "alice-laptop")

	resp, body := bob.authed(t, http.MethodGet, "/v1/console/device/pending/not-a-handle", bob.token)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("an unknown handle = %d (%s), want 404", resp.StatusCode, body)
	}
	if strings.Contains(string(body), "alice-laptop") {
		t.Errorf("an unknown handle was answered with someone else's registration: %s", body)
	}
}
