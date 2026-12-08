//go:build integration

package servercontract

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/developers-homelab/qalum/pkg/protocol"
)

func TestContract_DeviceKeyLifecycleAndConfirmationCode(t *testing.T) {
	srv := startContractServer(t, serverOptions{})
	admin := srv.login(seedAdminUser, seedAdminPass)

	// Create a non-admin local user (default member role) to test AUTH-100 permission enforcement.
	resp, body := admin.doJSON(http.MethodPost, "/v1/console/admin/users", map[string]any{
		"username":     "carol",
		"password":     "carol-pass-123",
		"display_name": "Carol Dev",
		"is_admin":     false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create carol = %d: %s", resp.StatusCode, body)
	}
	carol := srv.login("carol", "carol-pass-123")

	// 1) Direct device key registration + browser approve + poll.
	pub1, priv1, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("gen key1: %v", err)
	}
	resp, body = srv.anonJSON(http.MethodPost, "/v1/auth/devicekey/register", map[string]any{
		"public_key": base64.RawURLEncoding.EncodeToString(pub1),
		"hostname":   "workstation-1",
		"label":      "Workstation One",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("register device1 = %d: %s", resp.StatusCode, body)
	}
	var reg1 struct {
		Handle      string `json:"handle"`
		LoginURL    string `json:"login_url"`
		Fingerprint string `json:"fingerprint"`
	}
	mustUnmarshal(t, body, &reg1)
	if reg1.Handle == "" || !strings.Contains(reg1.LoginURL, reg1.Handle) || reg1.Fingerprint == "" {
		t.Fatalf("unexpected register response: %s", body)
	}

	// Poll while pending.
	resp, body = srv.anonJSON(http.MethodPost, "/v1/auth/devicekey/poll", map[string]any{"handle": reg1.Handle})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("poll pending = %d: %s", resp.StatusCode, body)
	}
	var poll1 struct {
		Status string `json:"status"`
		KeyID  string `json:"key_id"`
	}
	mustUnmarshal(t, body, &poll1)
	if poll1.Status != "pending" || poll1.KeyID != "" {
		t.Fatalf("expected pending poll, got %s", body)
	}

	// Browser views pending handle & approves.
	resp, body = admin.doJSON(http.MethodGet, "/v1/console/device/pending/"+reg1.Handle, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET pending handle = %d: %s", resp.StatusCode, body)
	}
	resp, body = admin.doJSON(http.MethodPost, "/v1/console/device/pending/"+reg1.Handle+"/approve", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("approve device1 = %d: %s", resp.StatusCode, body)
	}
	var approved1 struct {
		DeviceKey struct {
			ID          string `json:"id"`
			Fingerprint string `json:"fingerprint"`
			Hostname    string `json:"hostname"`
		} `json:"device_key"`
	}
	mustUnmarshal(t, body, &approved1)
	if approved1.DeviceKey.ID == "" || approved1.DeviceKey.Fingerprint != reg1.Fingerprint {
		t.Fatalf("unexpected approve response: %s", body)
	}
	keyID1 := approved1.DeviceKey.ID

	// Poll now returns approved + key_id.
	resp, body = srv.anonJSON(http.MethodPost, "/v1/auth/devicekey/poll", map[string]any{"handle": reg1.Handle})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("poll approved = %d: %s", resp.StatusCode, body)
	}
	mustUnmarshal(t, body, &poll1)
	if poll1.Status != "approved" || poll1.KeyID != keyID1 {
		t.Fatalf("expected approved key_id=%s, got %s", keyID1, body)
	}

	// 2) Device key Control Channel handshake: raw base64url, padded base64url, and single-use replay rejection.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	nonce := srv.issueDeviceChallenge(keyID1)
	sig := ed25519.Sign(priv1, protocol.ChallengeMessage(protocol.Audience(contractControlHost), keyID1, nonce))
	headers := http.Header{
		protocol.HeaderDeviceKeyID: {keyID1},
		protocol.HeaderChallenge:   {base64.RawURLEncoding.EncodeToString(nonce)},
		protocol.HeaderSignature:   {base64.RawURLEncoding.EncodeToString(sig)},
	}
	ws1, _, err := srv.dialControlChannel(ctx, headers)
	if err != nil {
		t.Fatalf("dial control channel with device key: %v", err)
	}
	// Replay exact same nonce/signature MUST be rejected (409 Conflict: challenge is not outstanding).
	_, replayResp, replayErr := srv.dialControlChannel(ctx, headers)
	if replayErr == nil {
		t.Fatal("expected replayed challenge to be rejected")
	}
	if replayResp != nil && replayResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on challenge replay, got %d", replayResp.StatusCode)
	}

	// Padded base64url encoding must also succeed.
	wsPadded, _, err := srv.dialDeviceControlChannel(ctx, keyID1, priv1, true)
	if err != nil {
		t.Fatalf("dial control channel with padded base64url: %v", err)
	}
	_ = wsPadded.Close(websocket.StatusNormalClosure, "bye")

	// 3) AUTH-100: Device-key signed management API requests.
	resp, body = srv.signedDeviceRequest(http.MethodGet, "/v1/console/me", nil, keyID1, priv1)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("signed GET /me (admin) = %d: %s", resp.StatusCode, body)
	}
	var meDoc map[string]any
	mustUnmarshal(t, body, &meDoc)
	if _, hasSessionID := meDoc["session_id"]; hasSessionID {
		t.Fatalf("device-key /me MUST NOT report session_id: %s", body)
	}

	// Admin device key can read /v1/console/admin/users.
	resp, body = srv.signedDeviceRequest(http.MethodGet, "/v1/console/admin/users", nil, keyID1, priv1)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("signed GET /admin/users (admin) = %d: %s", resp.StatusCode, body)
	}

	// Non-admin device key receives 403 naming users:read.
	carolKeyID, _, carolPriv := srv.registerAndApproveDevice(carol, "carol-laptop", "Carol Laptop")
	resp, body = srv.signedDeviceRequest(http.MethodGet, "/v1/console/admin/users", nil, carolKeyID, carolPriv)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("signed GET /admin/users (non-admin) = %d, want 403: %s", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), "users:read") {
		t.Fatalf("expected 403 body to name users:read, got: %s", body)
	}

	// 4) AUTH-014: Manual public key import via browser session -> 201 Created.
	pubManual, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("gen manual key: %v", err)
	}
	resp, body = admin.doJSON(http.MethodPost, "/v1/console/device/manual", map[string]any{
		"public_key": base64.StdEncoding.EncodeToString(pubManual),
		"hostname":   "headless-box",
		"label":      "Headless Box",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/console/device/manual = %d: %s", resp.StatusCode, body)
	}

	// 5) AUTH-026 / RFC 10027: Enable identity.deviceLoginConfirmation=true for admin.
	resp, body = admin.doJSON(http.MethodPut, "/v1/console/settings?scope=user", map[string]any{
		"values": map[string]string{
			"identity.deviceLoginConfirmation": "true",
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enable deviceLoginConfirmation = %d: %s", resp.StatusCode, body)
	}

	// 5a) Confirmation code happy path: wrong code decrements attempts_left, right code activates key.
	pub2, _, _ := ed25519.GenerateKey(rand.Reader)
	resp, body = srv.anonJSON(http.MethodPost, "/v1/auth/devicekey/register", map[string]any{
		"public_key": base64.RawURLEncoding.EncodeToString(pub2),
		"hostname":   "confirm-ok-box",
		"label":      "Confirm OK",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("register confirm-ok = %d: %s", resp.StatusCode, body)
	}
	var reg2 struct {
		Handle string `json:"handle"`
	}
	mustUnmarshal(t, body, &reg2)

	resp, body = admin.doJSON(http.MethodPost, "/v1/console/device/pending/"+reg2.Handle+"/approve", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("approve confirm-ok = %d: %s", resp.StatusCode, body)
	}
	var confirmOut struct {
		ConfirmationCode string `json:"confirmation_code"`
		ExpiresAt        string `json:"expires_at"`
	}
	mustUnmarshal(t, body, &confirmOut)
	if confirmOut.ConfirmationCode == "" {
		t.Fatalf("expected confirmation_code on approve, got %s", body)
	}

	// Poll shows awaiting_confirmation and MUST NOT leak confirmation_code.
	resp, body = srv.anonJSON(http.MethodPost, "/v1/auth/devicekey/poll", map[string]any{"handle": reg2.Handle})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("poll awaiting_confirmation = %d: %s", resp.StatusCode, body)
	}
	if strings.Contains(string(body), confirmOut.ConfirmationCode) {
		t.Fatalf("poll leaked confirmation_code! body=%s", body)
	}
	var pollAwait struct {
		Status string `json:"status"`
		KeyID  string `json:"key_id"`
	}
	mustUnmarshal(t, body, &pollAwait)
	if pollAwait.Status != "awaiting_confirmation" || pollAwait.KeyID != "" {
		t.Fatalf("expected awaiting_confirmation without key_id, got %s", body)
	}

	// Wrong confirmation code -> 400 with attempts_left > 0.
	resp, body = srv.anonJSON(http.MethodPost, "/v1/auth/devicekey/confirm", map[string]any{
		"handle": reg2.Handle,
		"code":   "0000-0000",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("wrong confirm code = %d, want 400: %s", resp.StatusCode, body)
	}
	var mismatch struct {
		AttemptsLeft int `json:"attempts_left"`
	}
	mustUnmarshal(t, body, &mismatch)
	if mismatch.AttemptsLeft < 1 {
		t.Fatalf("expected attempts_left >= 1 after first wrong code, got %s", body)
	}

	// Right confirmation code -> 200 approved with key_id.
	resp, body = srv.anonJSON(http.MethodPost, "/v1/auth/devicekey/confirm", map[string]any{
		"handle": reg2.Handle,
		"code":   confirmOut.ConfirmationCode,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("correct confirm code = %d: %s", resp.StatusCode, body)
	}
	var confirmDone struct {
		Status string `json:"status"`
		KeyID  string `json:"key_id"`
	}
	mustUnmarshal(t, body, &confirmDone)
	if confirmDone.Status != "approved" || confirmDone.KeyID == "" {
		t.Fatalf("expected approved with key_id, got %s", body)
	}

	// 5b) Exhaustion lockout: repeated wrong confirmation codes eventually hit attempts_left==0 and reject registration.
	pub3, _, _ := ed25519.GenerateKey(rand.Reader)
	resp, body = srv.anonJSON(http.MethodPost, "/v1/auth/devicekey/register", map[string]any{
		"public_key": base64.RawURLEncoding.EncodeToString(pub3),
		"hostname":   "confirm-lockout-box",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("register lockout = %d: %s", resp.StatusCode, body)
	}
	var reg3 struct {
		Handle string `json:"handle"`
	}
	mustUnmarshal(t, body, &reg3)
	resp, body = admin.doJSON(http.MethodPost, "/v1/console/device/pending/"+reg3.Handle+"/approve", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("approve lockout = %d: %s", resp.StatusCode, body)
	}
	var exhausted bool
	for i := 0; i < 10; i++ {
		resp, body = srv.anonJSON(http.MethodPost, "/v1/auth/devicekey/confirm", map[string]any{
			"handle": reg3.Handle,
			"code":   "WRONG-CODE",
		})
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("attempt %d: expected 400, got %d: %s", i+1, resp.StatusCode, body)
		}
		var mm struct {
			AttemptsLeft int `json:"attempts_left"`
		}
		mustUnmarshal(t, body, &mm)
		if mm.AttemptsLeft == 0 {
			exhausted = true
			break
		}
	}
	if !exhausted {
		t.Fatal("expected confirmation attempts to exhaust within 10 tries")
	}
	resp, body = srv.anonJSON(http.MethodPost, "/v1/auth/devicekey/poll", map[string]any{"handle": reg3.Handle})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("poll after lockout = %d: %s", resp.StatusCode, body)
	}
	var pollLock struct {
		Status string `json:"status"`
	}
	mustUnmarshal(t, body, &pollLock)
	if pollLock.Status != "rejected" {
		t.Fatalf("expected status=rejected after exhaustion, got %s", body)
	}

	// 6) Revoking device key 1 with explicit reason records revoke_reason and disconnects live ws1 immediately (AUTH-032).
	const reason = "laptop retired during incident"
	resp, body = admin.doJSON(http.MethodDelete, "/v1/console/me/devicekeys/"+keyID1, map[string]any{
		"reason": reason,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("revoke device key1 = %d: %s", resp.StatusCode, body)
	}

	// ws1 must close promptly.
	readCtx, readCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer readCancel()
	if _, _, rerr := ws1.Read(readCtx); rerr == nil {
		t.Fatal("expected live ws1 to close after device key revocation")
	}

	// Listing device keys shows revoked_at and exact revoke_reason.
	resp, body = admin.doJSON(http.MethodGet, "/v1/console/me/devicekeys", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /me/devicekeys = %d: %s", resp.StatusCode, body)
	}
	var keyList struct {
		DeviceKeys []struct {
			ID           string `json:"id"`
			RevokedAt    string `json:"revoked_at"`
			RevokeReason string `json:"revoke_reason"`
		} `json:"device_keys"`
	}
	mustUnmarshal(t, body, &keyList)
	foundRevoked := false
	for _, k := range keyList.DeviceKeys {
		if k.ID == keyID1 {
			if k.RevokedAt == "" || k.RevokeReason != reason {
				t.Fatalf("expected revoked key %s with reason %q, got %+v", keyID1, reason, k)
			}
			foundRevoked = true
		}
	}
	if !foundRevoked {
		t.Fatalf("revoked key %s missing from /me/devicekeys: %s", keyID1, body)
	}

	// Challenge for revoked key must return 401.
	resp, body = srv.anonJSON(http.MethodPost, "/v1/auth/devicekey/challenge", map[string]any{"key_id": keyID1})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("challenge for revoked key = %d, want 401: %s", resp.StatusCode, body)
	}
}

func TestContract_APIKeyLifecycleOwnershipAndSuspensionDisconnect(t *testing.T) {
	srv := startContractServer(t, serverOptions{})
	admin := srv.login(seedAdminUser, seedAdminPass)

	// Create a non-admin user Dave who will own an API key.
	resp, body := admin.doJSON(http.MethodPost, "/v1/console/admin/users", map[string]any{
		"username":     "dave",
		"password":     "dave-pass-123",
		"display_name": "Dave CI",
		"is_admin":     false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create dave = %d: %s", resp.StatusCode, body)
	}
	var createdDave struct {
		Principal struct {
			ID string `json:"id"`
		} `json:"principal"`
	}
	mustUnmarshal(t, body, &createdDave)
	daveID := createdDave.Principal.ID
	dave := srv.login("dave", "dave-pass-123")

	// Dave creates an API key. Contract: secret is non-empty (do NOT lock prefix format per AUTH-005 decision).
	resp, body = dave.doJSON(http.MethodPost, "/v1/console/me/apikeys", map[string]any{"label": "ci-runner"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create api key = %d: %s", resp.StatusCode, body)
	}
	var createdKey struct {
		APIKey struct {
			ID    string `json:"id"`
			Label string `json:"label"`
		} `json:"api_key"`
		Secret string `json:"secret"`
		Notice string `json:"notice"`
	}
	mustUnmarshal(t, body, &createdKey)
	if createdKey.APIKey.ID == "" || createdKey.Secret == "" || createdKey.Notice == "" {
		t.Fatalf("unexpected api key create response: %s", body)
	}

	// Open Control Channel with Authorization: Bearer <secret> and register prefix "dave-ci".
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	bearerHeaders := http.Header{"Authorization": {"Bearer " + createdKey.Secret}}
	ws, _, err := srv.dialControlChannel(ctx, bearerHeaders)
	if err != nil {
		t.Fatalf("dial control channel with api key: %v", err)
	}
	alloc := registerTunnelFrame(t, ctx, ws, protocol.Frame{
		T:      protocol.TypeRegister,
		Prefix: "dave-ci",
		Proto:  protocol.MinProtocolVersion,
	})
	if alloc.Allocated != "dave-ci" {
		t.Fatalf("expected allocated=dave-ci, got %+v", alloc)
	}

	// Verify ownership attribution: Dave's /me/connections shows this tunnel with principal_id == daveID.
	resp, body = dave.doJSON(http.MethodGet, "/v1/console/me/connections", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /me/connections = %d: %s", resp.StatusCode, body)
	}
	var myConns struct {
		Connections []struct {
			PrincipalID  string `json:"principal_id"`
			CredentialID string `json:"credential_id"`
			Prefix       string `json:"prefix"`
		} `json:"connections"`
	}
	mustUnmarshal(t, body, &myConns)
	if len(myConns.Connections) != 1 || myConns.Connections[0].PrincipalID != daveID || myConns.Connections[0].Prefix != "dave-ci" {
		t.Fatalf("expected tunnel attributed to human creator %s, got %s", daveID, body)
	}

	// Suspending creator Dave MUST immediately close the API-key tunnel (ID-057 / AUTH-061).
	resp, body = admin.doJSON(http.MethodPost, "/v1/console/admin/users/"+daveID+"/suspend", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("suspend dave = %d: %s", resp.StatusCode, body)
	}
	readCtx, readCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer readCancel()
	if _, _, rerr := ws.Read(readCtx); rerr == nil {
		t.Fatal("expected API-key tunnel to close when creator is suspended")
	}

	// Reconnecting with the API key while creator is suspended MUST fail (401/403).
	_, suspResp, suspErr := srv.dialControlChannel(ctx, bearerHeaders)
	if suspErr == nil {
		t.Fatal("expected API key reconnect to fail while creator is suspended")
	}
	if suspResp != nil && suspResp.StatusCode != http.StatusUnauthorized && suspResp.StatusCode != http.StatusForbidden {
		t.Fatalf("unexpected status for suspended owner API key: %d", suspResp.StatusCode)
	}

	// Resume Dave -> same API key works again (suspension did NOT revoke it).
	resp, body = admin.doJSON(http.MethodPost, "/v1/console/admin/users/"+daveID+"/resume", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("resume dave = %d: %s", resp.StatusCode, body)
	}
	ws2, _, err := srv.dialControlChannel(ctx, bearerHeaders)
	if err != nil {
		t.Fatalf("dial control channel after resume: %v", err)
	}

	// Revoke the API key -> disconnects live ws2 and rejects future reconnects.
	resp, body = admin.doJSON(http.MethodDelete, "/v1/console/admin/users/"+daveID+"/apikeys/"+createdKey.APIKey.ID, map[string]any{
		"reason": "key rotated",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("revoke api key = %d: %s", resp.StatusCode, body)
	}
	readCtx2, readCancel2 := context.WithTimeout(context.Background(), 5*time.Second)
	defer readCancel2()
	if _, _, rerr := ws2.Read(readCtx2); rerr == nil {
		t.Fatal("expected ws2 to close after API key revocation")
	}

	_, revResp, revErr := srv.dialControlChannel(ctx, bearerHeaders)
	if revErr == nil {
		t.Fatal("expected revoked API key to fail reconnect")
	}
	if revResp != nil && revResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on revoked API key, got %d", revResp.StatusCode)
	}
}

// registerTunnelFrame sends a register frame and returns the server's alloc frame.
func registerTunnelFrame(t *testing.T, ctx context.Context, ws *websocket.Conn, reg protocol.Frame) protocol.Frame {
	t.Helper()
	raw, err := protocol.Encode(reg)
	if err != nil {
		t.Fatalf("encode register: %v", err)
	}
	if err := ws.Write(ctx, websocket.MessageText, raw); err != nil {
		t.Fatalf("write register: %v", err)
	}
	typ, data, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read alloc: %v", err)
	}
	f, err := protocol.Unmarshal(typ == websocket.MessageBinary, data)
	if err != nil {
		t.Fatalf("unmarshal alloc: %v", err)
	}
	if f.T != protocol.TypeAlloc {
		t.Fatalf("expected alloc frame, got %+v", f)
	}
	return f
}
