//go:build integration

package console

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

// fakeOIDCAdmin stands in for the identity layer's provider registry. Its
// failure modes are set per test; the real rules are tested where they live.
type fakeOIDCAdmin struct {
	list    []OIDCProviderView
	listErr error
	err     error
	created []OIDCProviderInput
}

func (f *fakeOIDCAdmin) LocalAccounts() bool         { return true }
func (f *fakeOIDCAdmin) DefaultRegistration() string { return "approval" }
func (f *fakeOIDCAdmin) List(context.Context) ([]OIDCProviderView, error) {
	return f.list, f.listErr
}
func (f *fakeOIDCAdmin) Create(_ context.Context, in OIDCProviderInput, enabled bool) (OIDCProviderView, error) {
	if f.err != nil {
		return OIDCProviderView{}, f.err
	}
	f.created = append(f.created, in)
	return OIDCProviderView{ID: in.ID, Issuer: in.Issuer, ClientID: in.ClientID, HasSecret: in.ClientSecret != "",
		Registration: in.Registration,
		Source:       OIDCSourceUI, Editable: true, Enabled: enabled, Active: enabled}, nil
}
func (f *fakeOIDCAdmin) Update(_ context.Context, in OIDCProviderInput, enabled bool) (OIDCProviderView, error) {
	if f.err != nil {
		return OIDCProviderView{}, f.err
	}
	return OIDCProviderView{ID: in.ID, ClientID: in.ClientID, Source: OIDCSourceUI, Enabled: enabled}, nil
}
func (f *fakeOIDCAdmin) Delete(context.Context, string) error { return f.err }

const providersPath = PathPrefix + "admin/oidc/providers"

func TestOIDCProviderSettingsNeedThePermission(t *testing.T) {
	h := newWriteHarness(t)
	h.account(t, "bob", "correct-horse-battery-staple")
	token := h.tokenFor(t, "bob")

	for _, c := range []struct{ method, path, body string }{
		{http.MethodGet, providersPath, ""},
		{http.MethodPost, providersPath, `{"id":"a","issuer":"https://i","client_id":"c"}`},
		{http.MethodPut, providersPath + "/a", `{"client_id":"c"}`},
		{http.MethodDelete, providersPath + "/a", ""},
	} {
		resp := h.do(t, c.method, c.path, c.body, withBearer(token))
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s %s: status = %d, want 403", c.method, c.path, resp.StatusCode)
		}
	}
	if len(h.oidcAdmin.created) != 0 {
		t.Fatal("a caller without settings:write created a provider")
	}
}

func TestListShowsSourceAndTheRedirectURLButNeverASecret(t *testing.T) {
	h := newWriteHarness(t)
	_, token := h.admin(t, "root")
	h.oidcAdmin.list = []OIDCProviderView{
		{ID: "corp", Source: OIDCSourceConfig, Editable: false, Enabled: true, Active: true, HasSecret: true},
		{ID: "team", Source: OIDCSourceUI, Editable: true, Enabled: false, InactiveReason: "disabled"},
	}
	resp := h.do(t, http.MethodGet, providersPath, "", withBearer(token))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	body := decode(t, resp)
	list, _ := body["providers"].([]interface{})
	if len(list) != 2 {
		t.Fatalf("providers = %v", body["providers"])
	}
	corp, _ := list[0].(map[string]interface{})
	if corp["source"] != "config" || corp["editable"] != false || corp["has_secret"] != true {
		t.Fatalf("configured provider = %v", corp)
	}
	for _, p := range list {
		for k := range p.(map[string]interface{}) {
			if strings.Contains(k, "secret") && k != "has_secret" {
				t.Errorf("the view carries %q", k)
			}
		}
	}
	if u, _ := body["redirect_url"].(string); !strings.HasSuffix(u, PathPrefix+"auth/oidc/callback") {
		t.Errorf("redirect_url = %q", u)
	}
	// The page labels a provider with no setting of its own with what it
	// inherits, so the deployment default has to come with the list.
	if d, _ := body["default_registration"].(string); d != "approval" {
		t.Errorf("default_registration = %q, want approval", d)
	}
}

func TestCreateProviderCarriesItsRegistrationAndAuditsIt(t *testing.T) {
	// AUTH-052: `auto` is trust in a provider, so setting it is attributable.
	h := newWriteHarness(t)
	_, token := h.admin(t, "root")

	resp := h.do(t, http.MethodPost, providersPath,
		`{"id":"corp","issuer":"https://sso.corp.example","client_id":"cid","registration":"auto"}`,
		withBearer(token))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d, want 201", resp.StatusCode)
	}
	if len(h.oidcAdmin.created) != 1 || h.oidcAdmin.created[0].Registration != "auto" {
		t.Fatalf("registration did not reach the registry: %+v", h.oidcAdmin.created)
	}
	if !h.audit.anyDetailContains("registration:auto") {
		t.Error("the audit trail does not record the registration the provider was given")
	}
}

func TestCreateProviderIsAuditedWithoutTheSecret(t *testing.T) {
	h := newWriteHarness(t)
	_, token := h.admin(t, "root")

	resp := h.do(t, http.MethodPost, providersPath,
		`{"id":"team","issuer":"https://idp.example.com","client_id":"cid","client_secret":"hunter2-do-not-log"}`,
		withBearer(token))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d, want 201", resp.StatusCode)
	}
	if strings.Contains(decodeRaw(t, resp), "hunter2") {
		t.Error("the response echoed the client secret")
	}
	if len(h.oidcAdmin.created) != 1 || h.oidcAdmin.created[0].ClientSecret != "hunter2-do-not-log" {
		t.Fatalf("the secret did not reach the registry: %+v", h.oidcAdmin.created)
	}
	if h.audit.countOf("oidc_provider_created") != 1 {
		t.Fatalf("oidc_provider_created events = %d, want 1", h.audit.countOf("oidc_provider_created"))
	}
	if h.audit.anyDetailContains("hunter2") {
		t.Error("the audit trail recorded the client secret")
	}
}

func TestProviderErrorsMapToStatuses(t *testing.T) {
	h := newWriteHarness(t)
	_, token := h.admin(t, "root")
	body := `{"id":"a","issuer":"https://i","client_id":"c"}`

	for _, c := range []struct {
		err  error
		want int
	}{
		{ErrOIDCInvalid, http.StatusBadRequest},
		{ErrOIDCNotFound, http.StatusNotFound},
		{ErrOIDCReadOnly, http.StatusConflict},
		{ErrOIDCConflict, http.StatusConflict},
		{ErrOIDCLockout, http.StatusConflict},
	} {
		h.oidcAdmin.err = c.err
		if resp := h.do(t, http.MethodPost, providersPath, body, withBearer(token)); resp.StatusCode != c.want {
			t.Errorf("create with %v: status = %d, want %d", c.err, resp.StatusCode, c.want)
		}
		if resp := h.do(t, http.MethodDelete, providersPath+"/a", "", withBearer(token)); resp.StatusCode != c.want {
			t.Errorf("delete with %v: status = %d, want %d", c.err, resp.StatusCode, c.want)
		}
	}
}

func TestUpdateRefusesADifferentIDInTheBody(t *testing.T) {
	h := newWriteHarness(t)
	_, token := h.admin(t, "root")
	resp := h.do(t, http.MethodPut, providersPath+"/team", `{"id":"other","client_id":"c"}`, withBearer(token))
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
}

func TestStartWithNoActiveProviderIsNotFound(t *testing.T) {
	h := newOIDCHarness(t, &fakeOIDC{})
	resp := h.noRedirect(t, PathPrefix+"auth/oidc/start")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 when every provider was removed", resp.StatusCode)
	}
}

// decodeRaw returns the response body as text, for asserting what it does not
// contain.
func decodeRaw(t *testing.T, resp *http.Response) string {
	t.Helper()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// anyDetailContains reports whether any recorded audit detail mentions s.
func (f *fakeAudit) anyDetailContains(s string) bool {
	for _, e := range f.events {
		if strings.Contains(fmt.Sprint(e.detail), s) {
			return true
		}
	}
	return false
}
