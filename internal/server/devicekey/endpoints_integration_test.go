//go:build integration

package devicekey

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
)

// endpoints_test.go drives the registration endpoints over HTTP, because what
// matters here is response-shaped: what the CLI is told to print, what it is
// told to wait, and what a handle that was never issued gets back.

// --- a key store in memory; registrations use identity's own memory store ---

type memStore struct {
	keys map[string]*identity.DeviceKey
}

func newMemStore() *memStore {
	return &memStore{keys: map[string]*identity.DeviceKey{}}
}

func (m *memStore) CreateDeviceKey(_ context.Context, k *identity.DeviceKey) error {
	copy := *k
	m.keys[k.ID] = &copy
	return nil
}

func (m *memStore) DeviceKeyByID(_ context.Context, id string) (*identity.DeviceKey, error) {
	k, ok := m.keys[id]
	if !ok {
		return nil, identity.ErrNotFound
	}
	return k, nil
}

func (m *memStore) DeviceKeyByPublicKey(_ context.Context, pub ed25519.PublicKey) (*identity.DeviceKey, error) {
	for _, k := range m.keys {
		if k.PublicKey.Equal(pub) {
			return k, nil
		}
	}
	return nil, identity.ErrNotFound
}

func (m *memStore) DeviceKeysByPrincipal(_ context.Context, principalID string) ([]*identity.DeviceKey, error) {
	var out []*identity.DeviceKey
	for _, k := range m.keys {
		if k.PrincipalID == principalID {
			out = append(out, k)
		}
	}
	return out, nil
}

func (m *memStore) RevokeDeviceKey(_ context.Context, id, reason string, at time.Time) error {
	k, ok := m.keys[id]
	if !ok {
		return identity.ErrNotFound
	}
	if k.RevokedAt == nil {
		k.RevokedAt = &at
		k.RevokeReason = reason
	}
	return nil
}

func (m *memStore) TouchDeviceKey(_ context.Context, id string, at time.Time) error {
	if k, ok := m.keys[id]; ok {
		k.LastUsedAt = at
	}
	return nil
}

// --- harness ---

type harness struct {
	srv   *httptest.Server
	store *memStore
	svc   *identity.DeviceLoginService
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	store := newMemStore()
	svc := &identity.DeviceLoginService{
		Regs: identity.NewMemoryRegistrationStore(), Keys: store, PollInterval: 3 * time.Second,
	}
	h := &Handler{
		Service: svc,
		BaseURL: "https://qalum.example.com",
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	mux := http.NewServeMux()
	h.Register(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &harness{srv: srv, store: store, svc: svc}
}

func (h *harness) post(t *testing.T, path, body string) (*http.Response, map[string]any) {
	t.Helper()
	resp, err := http.Post(h.srv.URL+path, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	var decoded map[string]any
	raw, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(raw, &decoded)
	return resp, decoded
}

// --- tests ---

func TestRegisterReturnsAPrintableLoginURLAndAHandle(t *testing.T) {
	// AUTH-011 and AUTH-012: the client gets back a URL it prints as well as
	// opens, and a handle it polls with.
	h := newHarness(t)
	_, encoded := testPublicKey(t)

	resp, body := h.post(t, PathRegister, `{"public_key":"`+encoded+`","hostname":"remote-box"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	handle, _ := body["handle"].(string)
	if handle == "" {
		t.Fatal("no handle in the response")
	}
	loginURL, _ := body["login_url"].(string)
	if !strings.HasPrefix(loginURL, "https://qalum.example.com/") {
		t.Errorf("login_url = %q, want it built from BaseURL", loginURL)
	}
	if !strings.Contains(loginURL, handle) {
		t.Errorf("login_url %q does not name this registration; "+
			"AUTH-012 needs it to authorise the machine it was printed on", loginURL)
	}
	if body["poll_interval_seconds"] != float64(3) {
		t.Errorf("poll_interval_seconds = %v, want 3 (the server states it)", body["poll_interval_seconds"])
	}
	if body["expires_in_seconds"] == float64(0) {
		t.Error("expires_in_seconds = 0; the client cannot tell when to give up")
	}
	if fp, _ := body["fingerprint"].(string); !strings.HasPrefix(fp, "SHA256:") {
		t.Errorf("fingerprint = %q; the approver needs it to tell machines apart", fp)
	}
}

func TestRegisterEmitsNoUserCode(t *testing.T) {
	// AUTH-010: this is not a device authorization grant. A field named like
	// one would be a client's cue to print a code and ask for it to be typed.
	h := newHarness(t)
	_, encoded := testPublicKey(t)
	_, body := h.post(t, PathRegister, `{"public_key":"`+encoded+`"}`)
	for _, field := range []string{"user_code", "verification_uri", "verification_uri_complete", "device_code"} {
		if _, ok := body[field]; ok {
			t.Errorf("the response carries %q, which belongs to RFC 8628 (AUTH-010)", field)
		}
	}
}

func TestPollReportsPendingThenApprovedWithTheKeyID(t *testing.T) {
	h := newHarness(t)
	_, encoded := testPublicKey(t)
	_, reg := h.post(t, PathRegister, `{"public_key":"`+encoded+`"}`)
	handle, _ := reg["handle"].(string)

	_, body := h.post(t, PathPoll, `{"handle":"`+handle+`"}`)
	if body["status"] != "pending" {
		t.Fatalf("status = %v, want pending", body["status"])
	}
	if body["poll_interval_seconds"] != float64(3) {
		t.Errorf("a pending poll did not repeat the interval: %v", body["poll_interval_seconds"])
	}

	approval, err := h.svc.Approve(context.Background(), handle, "p1")
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	key := approval.Key

	_, body = h.post(t, PathPoll, `{"handle":"`+handle+`"}`)
	if body["status"] != "approved" {
		t.Fatalf("status = %v, want approved", body["status"])
	}
	if body["key_id"] != key.ID {
		t.Errorf("key_id = %v, want %q", body["key_id"], key.ID)
	}
}

func TestPollReportsRejection(t *testing.T) {
	h := newHarness(t)
	_, encoded := testPublicKey(t)
	_, reg := h.post(t, PathRegister, `{"public_key":"`+encoded+`"}`)
	handle, _ := reg["handle"].(string)

	if err := h.svc.Reject(context.Background(), handle, "p1"); err != nil {
		t.Fatalf("Reject: %v", err)
	}
	_, body := h.post(t, PathPoll, `{"handle":"`+handle+`"}`)
	if body["status"] != "rejected" {
		t.Errorf("status = %v, want rejected", body["status"])
	}
	if _, ok := body["key_id"]; ok {
		t.Error("a rejected registration handed back a key id")
	}
}

func TestPollingAHandleThatWasNeverIssuedIsNotFound(t *testing.T) {
	h := newHarness(t)
	resp, _ := h.post(t, PathPoll, `{"handle":"not-a-handle"}`)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
}

func TestAMalformedPublicKeyIsRefusedWithAReason(t *testing.T) {
	h := newHarness(t)
	cases := map[string]string{
		"missing":       `{}`,
		"not base64":    `{"public_key":"!!!!"}`,
		"wrong length":  `{"public_key":"` + base64.StdEncoding.EncodeToString([]byte("short")) + `"}`,
		"not even JSON": `{`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			resp, decoded := h.post(t, PathRegister, body)
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", resp.StatusCode)
			}
			if msg, _ := decoded["message"].(string); msg == "" {
				if decoded["error"] == nil {
					t.Errorf("the refusal carries no explanation: %v", decoded)
				}
			}
		})
	}
}

func TestBothEndpointsAcceptOnlyPOST(t *testing.T) {
	h := newHarness(t)
	for _, path := range []string{PathRegister, PathPoll} {
		for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
			req, err := http.NewRequest(method, h.srv.URL+path, nil)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("%s %s: %v", method, path, err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusMethodNotAllowed {
				t.Errorf("%s %s = %d, want 405", method, path, resp.StatusCode)
			}
			if allow := resp.Header.Get("Allow"); allow != http.MethodPost {
				t.Errorf("%s %s Allow = %q, want POST", method, path, allow)
			}
		}
	}
}

func TestAnOversizedHostnameIsRefused(t *testing.T) {
	// It is rendered to a person deciding whether to approve the key.
	h := newHarness(t)
	_, encoded := testPublicKey(t)
	resp, _ := h.post(t, PathRegister,
		`{"public_key":"`+encoded+`","hostname":"`+strings.Repeat("a", 300)+`"}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
}

func TestTheLoginURLFallsBackToTheRequestHostWhenBaseURLIsUnset(t *testing.T) {
	store := newMemStore()
	h := &Handler{
		Service: &identity.DeviceLoginService{Regs: identity.NewMemoryRegistrationStore(), Keys: store},
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	mux := http.NewServeMux()
	h.Register(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	resp, err := http.Post(srv.URL+PathRegister, "application/json",
		strings.NewReader(`{"public_key":"`+base64.StdEncoding.EncodeToString(pub)+`"}`))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	loginURL, _ := body["login_url"].(string)
	if !strings.HasPrefix(loginURL, srv.URL) {
		t.Errorf("login_url = %q, want it derived from the request host %q", loginURL, srv.URL)
	}
}
