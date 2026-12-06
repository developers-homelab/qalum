//go:build integration

package console

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// failure_test.go covers what the console does when its own dependencies fail.
// The distinction that matters is between "your credentials are wrong" and "the
// server is broken": reporting an outage as 401 sends a user to reset a
// password that was never the problem.

// brokenStore is a Store whose session read fails. Everything else delegates,
// so a login can succeed before the read starts failing.
type brokenStore struct {
	Store
	failSessionRead bool
}

var errStoreDown = errors.New("store: disk went away")

func (b *brokenStore) SessionByID(ctx context.Context, id string) (*Session, error) {
	if b.failSessionRead {
		return nil, errStoreDown
	}
	return b.Store.SessionByID(ctx, id)
}

func TestAStoreFailureIsFiveHundredNotUnauthorized(t *testing.T) {
	h := newHarness(t)
	broken := &brokenStore{Store: h.store}
	h.svc.store = broken

	p := h.principal(t, "alice")
	issued := h.login(t, p)

	handler := &Handler{Sessions: h.svc, Logger: discardLogger()}
	srv := httptest.NewServer(handler.Routes())
	t.Cleanup(srv.Close)

	broken.failSessionRead = true
	req, err := http.NewRequest(http.MethodGet, srv.URL+PathPrefix+"me", nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+issued.AccessToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET me: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 -- a store outage reported as 401 sends the user to reset a working password", resp.StatusCode)
	}
	// ERR-004: the response says nothing about the internal cause.
	body := decode(t, resp)
	if s := mustJSON(t, body); strings.Contains(s, "disk") || strings.Contains(s, "store:") {
		t.Fatalf("the response leaks the internal error: %s", s)
	}
}

// failingAudit rejects every write, standing in for a full disk or a locked
// database.
type failingAudit struct{}

func (failingAudit) Record(context.Context, string, string, string, map[string]interface{}) error {
	return errors.New("audit: database is locked")
}

// An audit-store fault must not become an outage: the login already happened,
// and refusing it afterwards would be reporting a failure that did not occur.
// The identical rule is stated for the tunnel path in session_recorder.go.
func TestLoginSucceedsWhenTheAuditWriteFails(t *testing.T) {
	h := newHarness(t)
	h.svc.audit = failingAudit{}

	issued, err := h.svc.Login(context.Background(), h.principal(t, "alice"), SessionMeta{})
	if err != nil {
		t.Fatalf("Login with a failing audit store: %v", err)
	}
	if _, _, err := h.svc.Resolve(context.Background(), issued.AccessToken); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
}

// A missing audit recorder is not a failure either: the service is used in
// tests and tools that have no audit store wired.
func TestServiceWorksWithNoAuditRecorder(t *testing.T) {
	h := newHarness(t)
	h.svc.audit = nil

	issued, err := h.svc.Login(context.Background(), h.principal(t, "alice"), SessionMeta{})
	if err != nil {
		t.Fatalf("Login with no audit recorder: %v", err)
	}
	if err := h.svc.Logout(context.Background(), issued.Session); err != nil {
		t.Fatalf("Logout with no audit recorder: %v", err)
	}
}

// A handler with no logger configured must not panic on the path that logs.
func TestHandlerFallsBackToTheDefaultLogger(t *testing.T) {
	h := newHarness(t)
	broken := &brokenStore{Store: h.store, failSessionRead: true}
	h.svc.store = broken

	handler := &Handler{Sessions: h.svc, PollInterval: time.Second}
	req := httptest.NewRequest(http.MethodGet, PathPrefix+"me", nil)
	req.Header.Set("Authorization", "Bearer whatever")
	rec := httptest.NewRecorder()
	handler.Routes().ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 for a garbage token", rec.Code)
	}
}
