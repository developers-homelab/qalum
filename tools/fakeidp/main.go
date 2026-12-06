// Command fakeidp is a throwaway OIDC provider for local verification.
//
// It exists because there is otherwise no way to exercise the OIDC paths
// (ID-044 discovery, ID-046 token validation, CN-018 browser login) against a
// running server without a real identity provider. It signs real RS256 tokens
// with a key generated at startup, so the server's verification is doing its
// actual work.
//
// It is NOT a security product and must never be pointed at anything that
// matters: it authorises every request without asking who is asking. The whole
// point is to be a provider that always says yes, so the code under test is the
// relying party.
//
//	go run ./tools/fakeidp -listen 127.0.0.1:19000 -client-id qalum-console
//
// Then configure the server with issuer = http://<listen> and that client id;
// the console sends <control host>/v1/console/auth/oidc/callback as the callback.
package main

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sync"
	"time"

	jose "github.com/go-jose/go-jose/v4"
)

func main() {
	var (
		listen   = flag.String("listen", "127.0.0.1:19000", "address to serve on")
		issuer   = flag.String("issuer", "", "issuer URL; defaults to http://<listen>")
		clientID = flag.String("client-id", "qalum-console", "the aud claim to mint")
		subject  = flag.String("subject", "idp-dev-1", "the sub claim to mint")
		email    = flag.String("email", "dev@example.com", "the email claim")
		name     = flag.String("name", "Dev From IdP", "the name claim")
		domain   = flag.String("hd", "example.com", "the hd claim, for adminClaim testing")
		autoOK   = flag.Bool("auto", false, "skip the consent page and redirect immediately")
	)
	flag.Parse()

	base := *issuer
	if base == "" {
		base = "http://" + *listen
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		log.Fatalf("fakeidp: generate key: %v", err)
	}

	var mu sync.Mutex
	nonces := map[string]string{}

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{
			"issuer":                                base,
			"authorization_endpoint":                base + "/auth",
			"token_endpoint":                        base + "/token",
			"jwks_uri":                              base + "/jwks",
			"response_types_supported":              []string{"code"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{
			Key:       key.Public(),
			KeyID:     "fakeidp-1",
			Algorithm: string(jose.RS256),
			Use:       "sig",
		}}})
	})
	mux.HandleFunc("/auth", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		code := "code-" + q.Get("state")
		mu.Lock()
		nonces[code] = q.Get("nonce")
		mu.Unlock()

		back, err := url.Parse(q.Get("redirect_uri"))
		if err != nil {
			http.Error(w, "bad redirect_uri", http.StatusBadRequest)
			return
		}
		rq := back.Query()
		rq.Set("code", code)
		rq.Set("state", q.Get("state"))
		back.RawQuery = rq.Encode()

		if *autoOK {
			http.Redirect(w, r, back.String(), http.StatusFound)
			return
		}
		// A page with a button, so a human driving a browser sees the hop
		// rather than a redirect they cannot observe.
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<!DOCTYPE html><html lang="en"><head><meta charset="utf-8">
<title>fakeidp</title><style>
body{font:14px system-ui;background:#101418;color:#dfe6ef;display:grid;place-items:center;height:100vh;margin:0}
.c{border:1px solid #2a3341;border-radius:8px;padding:1.5rem;background:#171d26;max-width:22rem}
a{display:block;text-align:center;margin-top:1rem;padding:.5rem;border:1px solid #2a3341;border-radius:4px;color:#5eb0ef;text-decoration:none}
code{color:#8d9bad}
</style></head><body><div class="c">
<h1>fakeidp</h1>
<p>This provider authorises everyone. Signing in as <code>%s</code>.</p>
<a id="continue" href="%s">Continue</a>
</div></body></html>`, *email, back.String())
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		code := r.PostFormValue("code")
		mu.Lock()
		nonce, ok := nonces[code]
		delete(nonces, code)
		mu.Unlock()
		if !ok {
			http.Error(w, "unknown code", http.StatusBadRequest)
			return
		}
		signer, err := jose.NewSigner(
			jose.SigningKey{Algorithm: jose.RS256, Key: key},
			(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", "fakeidp-1"),
		)
		if err != nil {
			http.Error(w, "signer", http.StatusInternalServerError)
			return
		}
		payload, _ := json.Marshal(map[string]any{
			"iss":            base,
			"sub":            *subject,
			"aud":            *clientID,
			"exp":            time.Now().Add(10 * time.Minute).Unix(),
			"iat":            time.Now().Unix(),
			"nonce":          nonce,
			"email":          *email,
			"email_verified": true,
			"name":           *name,
			"hd":             *domain,
		})
		obj, err := signer.Sign(payload)
		if err != nil {
			http.Error(w, "sign", http.StatusInternalServerError)
			return
		}
		raw, err := obj.CompactSerialize()
		if err != nil {
			http.Error(w, "serialize", http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{
			"access_token": "fakeidp-access-token",
			"token_type":   "Bearer",
			"expires_in":   300,
			"id_token":     raw,
		})
	})

	log.Printf("fakeidp: issuer %s, aud %s, sub %s", base, *clientID, *subject)
	srv := &http.Server{Addr: *listen, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(srv.ListenAndServe())
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
