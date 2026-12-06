//go:build integration

package devicekey

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
)

type fixedClient struct {
	addr    string
	trusted bool
}

func (c fixedClient) ClientInfo(*http.Request) (string, bool) { return c.addr, c.trusted }

func TestARegistrationRecordsWhereTheLoginRan(t *testing.T) {
	// AUTH-025: the person deciding is shown where `qalum login` ran, so
	// the address has to be captured when the anonymous request arrives --
	// nothing else ever sees that machine.
	regs := identity.NewMemoryRegistrationStore()
	svc := &identity.DeviceLoginService{Regs: regs, Keys: newMemStore()}
	h := &Handler{Service: svc, Client: fixedClient{"203.0.113.7", true},
		BaseURL: "https://qalum.example.com", Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	mux := http.NewServeMux()
	h.Register(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	hh := &harness{srv: srv, svc: svc}

	_, encoded := testPublicKey(t)
	_, body := hh.post(t, PathRegister, `{"public_key":"`+encoded+`"}`)
	handle, _ := body["handle"].(string)
	reg, err := regs.RegistrationByHandle(context.Background(), handle)
	if err != nil {
		t.Fatalf("RegistrationByHandle: %v", err)
	}
	if reg.ClientAddress != "203.0.113.7" || !reg.ClientAddressTrusted {
		t.Errorf("recorded %q (trusted %v), want 203.0.113.7 (trusted)", reg.ClientAddress, reg.ClientAddressTrusted)
	}
}

// downRegistrations is a registration store that cannot be reached.
type downRegistrations struct{}

func (downRegistrations) CreateRegistration(context.Context, *identity.DeviceRegistration) error {
	return identity.ErrUnavailable
}
func (downRegistrations) RegistrationByHandle(context.Context, string) (*identity.DeviceRegistration, error) {
	return nil, identity.ErrUnavailable
}
func (downRegistrations) UpdateRegistration(context.Context, string, func(*identity.DeviceRegistration) error) (*identity.DeviceRegistration, error) {
	return nil, identity.ErrUnavailable
}

func TestRegisterAndPollSayTheServerIsUnavailableWhenTheCacheIs(t *testing.T) {
	svc := &identity.DeviceLoginService{Regs: downRegistrations{}, Keys: newMemStore()}
	h := &Handler{Service: svc, BaseURL: "https://qalum.example.com",
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	mux := http.NewServeMux()
	h.Register(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	hh := &harness{srv: srv, svc: svc}

	_, encoded := testPublicKey(t)
	for path, body := range map[string]string{
		PathRegister: `{"public_key":"` + encoded + `"}`,
		PathPoll:     `{"handle":"abc"}`,
	} {
		resp, doc := hh.post(t, path, body)
		if resp.StatusCode != http.StatusServiceUnavailable || doc["error"] != "unavailable" {
			t.Errorf("%s: %d %v, want 503 unavailable -- a 404 would tell the CLI its login is gone", path, resp.StatusCode, doc["error"])
		}
	}
}

func TestAKeyBeingWrittenIsStillPendingToTheClient(t *testing.T) {
	h := newHarness(t)
	_, encoded := testPublicKey(t)
	_, reg := h.post(t, PathRegister, `{"public_key":"`+encoded+`"}`)
	handle, _ := reg["handle"].(string)
	now := time.Now().UTC()
	if _, err := h.svc.Regs.UpdateRegistration(context.Background(), handle, func(r *identity.DeviceRegistration) error {
		r.Status, r.DecidedBy, r.DecidedAt = identity.RegistrationApproving, "p1", &now
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, body := h.post(t, PathPoll, `{"handle":"`+handle+`"}`)
	if body["status"] != "pending" {
		t.Errorf("status = %v, want pending: approving is a moment inside the server", body["status"])
	}
}
