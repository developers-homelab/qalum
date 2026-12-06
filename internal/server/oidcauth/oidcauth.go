// Package oidcauth holds what the server needs to accept an OpenID Connect
// sign-in: the verified claim set, the interfaces the console's callback uses
// to reach a provider, and the discovery endpoint a client queries before it
// prompts for anything.
package oidcauth

import (
	"context"
	"encoding/json"
	"net/http"

	"golang.org/x/oauth2"
)

// OAuthConfigGetter builds the oauth2 config for one provider and redirect.
type OAuthConfigGetter interface {
	OAuthConfig(ctx context.Context, providerID, redirectURL string) (*oauth2.Config, error)
}

// IDTokenVerifier verifies an OIDC ID token and returns its claims.
type IDTokenVerifier interface {
	Verify(ctx context.Context, providerID, nonce, rawIDToken string) (*Claims, error)
}

// Claims is the verified claim set from an OIDC ID token.
type Claims struct {
	Issuer        string
	Subject       string
	Email         string
	EmailVerified bool
	Name          string
	Raw           map[string]interface{}
}

// ProviderInfo is what a login page may show about one configured provider.
type ProviderInfo struct {
	ID     string
	Label  string
	Issuer string
}

// ProviderLister lists and describes the configured providers.
type ProviderLister interface {
	List() []string
	Info(id string) (ProviderInfo, bool)
}

// MethodsResponse answers GET /v1/auth/device/methods (CD-004): what ways in
// this deployment has. The client asks before prompting and never hardcodes
// provider knowledge (CD-004).
//
// It no longer carries `device_flow` or `verification_uri`. Both described the
// RFC 8628 grant that AUTH-010 removed, and a server that kept advertising them
// was offering a way in that the design says does not exist -- which is how a
// removed flow stayed live and reachable long after it was superseded.
type MethodsResponse struct {
	// LocalAccount is the ID-020 password sign-in to the console, which is
	// where a `qalum login` is approved. A deployment with no IdP
	// configured still has a way in, and a client that cannot see it has no
	// way to find out except by guessing. A password opens no channel by
	// itself (AUTH-001).
	LocalAccount bool `json:"local_account"`
	// DeviceKey is the AUTH-001 path: register a public key and have a person
	// approve it. Always true -- it is how `qalum login` works -- and named
	// here so a client can tell a current server from one that predates it.
	DeviceKey bool `json:"device_key"`
	// Providers is an opaque list; the client does not interpret it (CD-004).
	Providers []string `json:"providers,omitempty"`
}

// MethodsHandler serves discovery. It MUST answer on every deployment: CD-004
// makes it the client's mandatory first step, so a server that 404s here has
// no discoverable login path at all.
type MethodsHandler struct {
	ProviderList  ProviderLister
	LocalAccounts bool
}

// ServeMethods handles GET /v1/auth/device/methods (CD-004).
//
// The path keeps its historical name: it is what deployed clients call, and
// renaming it would break them for no gain the user can see.
func (h *MethodsHandler) ServeMethods(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	var providers []string
	if h.ProviderList != nil {
		providers = h.ProviderList.List()
	}
	_ = json.NewEncoder(w).Encode(MethodsResponse{
		LocalAccount: h.LocalAccounts,
		DeviceKey:    true,
		Providers:    providers,
	})
}
