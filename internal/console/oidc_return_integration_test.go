//go:build integration

package console

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/identity"
)

// oidc_return_test.go covers AUTH-028: a login through an identity provider
// comes back to the console page it started from. The defect it replaces sent
// every OIDC login to the front page, so a person who had opened a device
// approval link and signed in with SSO lost the link on the way through.

const approvalRoute = "/devices/approve?handle=h-abc_123"

func TestAnOIDCLoginReturnsToThePageItStartedFrom(t *testing.T) {
	provider := &fakeOIDC{
		providers: []OIDCProviderInfo{{ID: "keycloak"}},
		verified:  aVerifiedIdentity("alice"),
	}
	h := newOIDCHarness(t, provider)
	p := aPrincipal("pr-1", "alice")
	if err := h.principals.CreatePrincipal(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	h.bind(t, p.ID, provider.verified)

	start := h.noRedirect(t, PathPrefix+"auth/oidc/start?provider=keycloak&return="+url.QueryEscape(approvalRoute))
	// The page travels in the sealed cookie, not to the provider.
	if strings.Contains(start.Header.Get("Location"), "h-abc_123") {
		t.Errorf("the return page was sent to the identity provider: %s", start.Header.Get("Location"))
	}
	cb := h.noRedirect(t,
		PathPrefix+"auth/oidc/callback?code=c&state="+url.QueryEscape(provider.seenState), txnCookie(t, start))
	if got, want := cb.Header.Get("Location"), "/console"+approvalRoute; got != want {
		t.Fatalf("Location = %q, want %q", got, want)
	}
}

func TestAFailedOIDCLoginShowsTheSignInOnThePageItStartedFrom(t *testing.T) {
	provider := &fakeOIDC{
		providers: []OIDCProviderInfo{{ID: "keycloak"}},
		verified:  aVerifiedIdentity("alice"),
	}
	h := newOIDCHarness(t, provider)
	start := h.noRedirect(t, PathPrefix+"auth/oidc/start?provider=keycloak&return="+url.QueryEscape(approvalRoute))
	cb := h.noRedirect(t, PathPrefix+"auth/oidc/callback?code=c&state=not-the-state", txnCookie(t, start))
	loc := cb.Header.Get("Location")
	if !strings.HasPrefix(loc, "/console"+approvalRoute+"#login_error=") {
		t.Fatalf("Location = %q, want the approval page with the reason in the fragment", loc)
	}
}

func TestAReturnThatIsNotAConsoleRouteLandsOnTheFrontPage(t *testing.T) {
	for _, ret := range []string{
		"//evil.example/path",
		"https://evil.example/",
		"/\\evil.example",
		"javascript:alert(1)",
		"/../admin",
		"/devices/./approve",
		"devices/approve",
		"/devices\napprove",
		"/" + strings.Repeat("a", maxReturnPath),
	} {
		t.Run(ret, func(t *testing.T) {
			provider := &fakeOIDC{
				providers: []OIDCProviderInfo{{ID: "keycloak"}},
				verified:  aVerifiedIdentity("alice"),
			}
			h := newOIDCHarness(t, provider)
			p := aPrincipal("pr-1", "alice")
			if err := h.principals.CreatePrincipal(context.Background(), p); err != nil {
				t.Fatal(err)
			}
			h.bind(t, p.ID, provider.verified)
			start := h.noRedirect(t, PathPrefix+"auth/oidc/start?provider=keycloak&return="+url.QueryEscape(ret))
			if start.StatusCode != http.StatusFound {
				t.Fatalf("start = %d: a bad return page must not stop the login", start.StatusCode)
			}
			cb := h.noRedirect(t,
				PathPrefix+"auth/oidc/callback?code=c&state="+url.QueryEscape(provider.seenState), txnCookie(t, start))
			if loc := cb.Header.Get("Location"); loc != PagePath {
				t.Fatalf("Location = %q, want %q", loc, PagePath)
			}
		})
	}
}

func TestAFirstSignInCarriesThePageThroughTheAccountChoice(t *testing.T) {
	// AUTH-050: an unknown sign-in goes to the create-or-bind page first. The
	// page it started from has to survive that detour too.
	provider := &fakeOIDC{
		providers: []OIDCProviderInfo{{ID: "keycloak"}},
		verified:  aVerifiedIdentity("newcomer"),
	}
	h := newOIDCHarnessWithMode(t, provider, identity.RegistrationAuto)
	start := h.noRedirect(t, PathPrefix+"auth/oidc/start?provider=keycloak&return="+url.QueryEscape(approvalRoute))
	cb := h.noRedirect(t,
		PathPrefix+"auth/oidc/callback?code=c&state="+url.QueryEscape(provider.seenState), txnCookie(t, start))
	if loc := cb.Header.Get("Location"); loc != LinkPagePath {
		t.Fatalf("Location = %q, want the link page %q, unchanged", loc, LinkPagePath)
	}
	link := linkCookie(t, cb)

	resp := h.post(t, PathPrefix+"auth/oidc/create", "{}", withRawCookie(oidcLinkCookie, link.Value))
	body := decode(t, resp)
	if resp.StatusCode != http.StatusOK || body["return_to"] != approvalRoute {
		t.Fatalf("create = %d %v, want return_to %q", resp.StatusCode, body, approvalRoute)
	}
}

func TestTheOIDCCallbackAddressKeepsTheServersPort(t *testing.T) {
	// control.host has no port; a server reached on 8443 sent the IdP a
	// callback on 443, where nothing answered.
	provider := &fakeOIDC{providers: []OIDCProviderInfo{{ID: "keycloak"}}, verified: aVerifiedIdentity("alice")}
	h := newOIDCHarness(t, provider)
	req, _ := http.NewRequest(http.MethodGet, h.srv.URL+PathPrefix+"auth/oidc/start?provider=keycloak", nil)
	req.Host = "control.example.com:8443"
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if want := "https://control.example.com:8443" + PathPrefix + "auth/oidc/callback"; provider.seenRedirect != want {
		t.Fatalf("callback sent to the IdP = %q, want %q", provider.seenRedirect, want)
	}
}
