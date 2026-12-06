//go:build integration

package console

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
)

// review_fixes_test.go pins what the 2026-10-30 review found: a bind that was
// throttled or could not check the password reported "wrong password", an
// IdP refusal dropped the page the login started from, and an empty settings
// body read as "turn the confirmation code off".

type unreachableThrottle struct{}

func (unreachableThrottle) Reserve(context.Context, string, string, time.Time) (time.Duration, error) {
	return 0, errors.New("dial tcp: connection refused")
}
func (unreachableThrottle) Succeed(context.Context, string, string, time.Time) error {
	return errors.New("dial tcp: connection refused")
}

func TestAThrottledBindSaysHowLongToWaitNotWrongPassword(t *testing.T) {
	provider := &fakeOIDC{providers: []OIDCProviderInfo{{ID: "keycloak"}}, verified: aVerifiedIdentity("newcomer")}
	h := newOIDCHarnessWithMode(t, provider, identity.RegistrationAuto)
	h.account(t, "dev", "right-password")
	// From the address the bind below comes from: the steep backoff is that
	// source's own (ID-022).
	for i := 0; i <= identity.PairThrottle.Free; i++ {
		_, _ = h.accounts.Authenticate(context.Background(), "dev", "wrong", "127.0.0.1")
	}
	link := h.pendingLink(t, provider)
	resp := h.post(t, PathPrefix+"auth/oidc/bind", `{"username":"dev","password":"right-password"}`,
		withRawCookie(oidcLinkCookie, link.Value))
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("bind while throttled = %d (Retry-After %q), want 429 with a wait", resp.StatusCode, resp.Header.Get("Retry-After"))
	}
}

func TestABindThatCannotCheckThePasswordIsA503(t *testing.T) {
	provider := &fakeOIDC{providers: []OIDCProviderInfo{{ID: "keycloak"}}, verified: aVerifiedIdentity("newcomer")}
	h := newOIDCHarnessWithMode(t, provider, identity.RegistrationAuto)
	h.account(t, "dev", "right-password")
	h.accounts.UseThrottle(unreachableThrottle{})
	link := h.pendingLink(t, provider)
	resp := h.post(t, PathPrefix+"auth/oidc/bind", `{"username":"dev","password":"right-password"}`,
		withRawCookie(oidcLinkCookie, link.Value))
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("bind with the throttle down = %d, want 503: the password was never checked", resp.StatusCode)
	}
}

func TestAnIdPRefusalStillComesBackToThePage(t *testing.T) {
	provider := &fakeOIDC{providers: []OIDCProviderInfo{{ID: "keycloak"}}, err: errors.New("token endpoint said no")}
	h := newOIDCHarness(t, provider)
	start := h.noRedirect(t, PathPrefix+"auth/oidc/start?provider=keycloak&return="+url.QueryEscape(approvalRoute))
	cb := h.noRedirect(t,
		PathPrefix+"auth/oidc/callback?code=c&state="+url.QueryEscape(provider.seenState), txnCookie(t, start))
	if loc := cb.Header.Get("Location"); !strings.HasPrefix(loc, "/console"+approvalRoute+"#login_error=") {
		t.Fatalf("Location = %q, want the approval page with the reason", loc)
	}
}
