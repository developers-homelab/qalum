//go:build integration

package oidc

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
)

// fakeidp_test.go stands up a minimal OIDC provider so the Relying Party path
// (ID-044 discovery, ID-045 JWKS caching, ID-046 token validation) can be
// tested against real RSA signatures rather than a stub verifier.

type fakeIDP struct {
	*httptest.Server
	key      *rsa.PrivateKey
	kid      string
	discHits int64 // discovery fetches, for ID-044 caching assertions
	jwksHits int64 // JWKS fetches, for ID-045 refresh assertions
}

func newFakeIDP(t *testing.T) *fakeIDP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	idp := &fakeIDP{key: key, kid: "test-key-1"}

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&idp.discHits, 1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                idp.URL,
			"authorization_endpoint":                idp.URL + "/auth",
			"token_endpoint":                        idp.URL + "/token",
			"device_authorization_endpoint":         idp.URL + "/device",
			"userinfo_endpoint":                     idp.URL + "/userinfo",
			"jwks_uri":                              idp.URL + "/jwks",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&idp.jwksHits, 1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{
			Keys: []jose.JSONWebKey{{
				Key:       key.Public(),
				KeyID:     idp.kid,
				Algorithm: string(jose.RS256),
				Use:       "sig",
			}},
		})
	})

	idp.Server = httptest.NewServer(mux)
	t.Cleanup(idp.Close)
	return idp
}

// idTokenClaims are the ID-token fields the tests vary.
type idTokenClaims struct {
	Issuer        string `json:"iss"`
	Subject       string `json:"sub"`
	Audience      string `json:"aud"`
	Expiry        int64  `json:"exp"`
	IssuedAt      int64  `json:"iat"`
	Nonce         string `json:"nonce,omitempty"`
	Email         string `json:"email,omitempty"`
	EmailVerified *bool  `json:"email_verified,omitempty"`
	Name          string `json:"name,omitempty"`
	HD            string `json:"hd,omitempty"`
}

// defaultClaims is a valid token for this IdP and client.
func (f *fakeIDP) defaultClaims(clientID, nonce string) idTokenClaims {
	verified := true
	return idTokenClaims{
		Issuer:        f.URL,
		Subject:       "user-123",
		Audience:      clientID,
		Expiry:        time.Now().Add(10 * time.Minute).Unix(),
		IssuedAt:      time.Now().Unix(),
		Nonce:         nonce,
		Email:         "dev@example.com",
		EmailVerified: &verified,
		Name:          "Dev User",
	}
}

// sign mints an RS256 ID token with the IdP's key.
func (f *fakeIDP) sign(t *testing.T, claims idTokenClaims) string {
	t.Helper()
	return f.signWith(t, f.key, f.kid, claims)
}

// signWith mints a token with an arbitrary key, for signature-rejection tests.
func (f *fakeIDP) signWith(t *testing.T, key *rsa.PrivateKey, kid string, claims idTokenClaims) string {
	t.Helper()
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.RS256, Key: key},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", kid),
	)
	if err != nil {
		t.Fatalf("new signer: %v", err)
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}
	obj, err := signer.Sign(payload)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	raw, err := obj.CompactSerialize()
	if err != nil {
		t.Fatalf("serialize: %v", err)
	}
	return raw
}

// managerFor builds a Manager with one provider pointed at the fake IdP.
func managerFor(f *fakeIDP, clientID string) *Manager {
	return NewManager([]ProviderConfig{{
		ID:           "test",
		Issuer:       f.URL,
		ClientID:     clientID,
		ClientSecret: "test-secret",
	}})
}
