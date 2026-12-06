//go:build integration

package bootstrap

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/client"
	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/identity"
	wire "github.com/developers-homelab/qalum/pkg/protocol"
)

// devicekey_binding_itest_test.go holds a device-key signature to what it was
// made for.
//
// A signature that only proves "the holder of this key asked for a nonce" can
// be lifted off one request and put on another by anyone on the path -- a
// plaintext hop, or the edge proxy, which the specification places outside
// QALUM's trust boundary (§1). A signature that does not name the server it
// was made for can be relayed, by a server the client was pointed at, to one it
// was not.

// controlHost is the name startServer gives the server, and so the name a
// correctly configured client addresses it by.
const controlHost = "control.example.com"

// signAsTheCLI returns the headers `qalum admin` puts on a request for
// method and path, addressed to host and carrying body. It signs with the
// function the CLI calls, so the two cannot drift.
func (a *adminClient) signAsTheCLI(method, path, host string, body []byte) http.Header {
	a.t.Helper()
	nonce, _, err := a.deps.TunnelAuth.IssueChallenge(context.Background(), a.keyID)
	if err != nil {
		a.t.Fatalf("IssueChallenge: %v", err)
	}
	req, err := http.NewRequest(method, a.base+path, bytes.NewReader(body))
	if err != nil {
		a.t.Fatalf("request: %v", err)
	}
	req.Host = host
	wire.SignRequest(req, body, a.keyID, a.priv, nonce)
	h := http.Header{}
	for _, k := range []string{wire.HeaderDeviceKeyID, wire.HeaderChallenge, wire.HeaderSignature} {
		h.Set(k, req.Header.Get(k))
	}
	return h
}

// send delivers a request to the server with the given device-key headers,
// whatever they were signed for.
func (a *adminClient) send(method, path, host string, body []byte, signed http.Header) (*http.Response, []byte) {
	a.t.Helper()
	req, err := http.NewRequest(method, a.base+path, bytes.NewReader(body))
	if err != nil {
		a.t.Fatalf("request: %v", err)
	}
	req.Host = host
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range signed {
		req.Header[k] = v
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, _ := io.ReadAll(resp.Body)
	return resp, out
}

func TestAnAdminSignatureAuthorisesOnlyTheRequestItWasMadeFor(t *testing.T) {
	// AUTH-100 signs the request. Headers lifted off a harmless read must not
	// carry another method and path to the server.
	a := newAdminClient(t, identity.RoleAdmin, identity.RoleUser)

	signed := a.signAsTheCLI(http.MethodGet, "/v1/console/me", controlHost, nil)
	resp, body := a.send(http.MethodGet, "/v1/console/admin/users", controlHost, nil, signed)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("a signature made for GET /v1/console/me was accepted for GET /v1/console/admin/users: %d (%s)",
			resp.StatusCode, body)
	}

	// The control: the same caller, signing the request it actually sends.
	resp, body = a.send(http.MethodGet, "/v1/console/admin/users", controlHost, nil,
		a.signAsTheCLI(http.MethodGet, "/v1/console/admin/users", controlHost, nil))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("a correctly signed request = %d (%s)", resp.StatusCode, body)
	}
}

func TestAnAdminSignatureCoversTheRequestBody(t *testing.T) {
	// The body is the request too: granting `user` and granting `admin` differ
	// only there.
	a := newAdminClient(t, identity.RoleAdmin, identity.RoleUser)
	ctx := context.Background()
	bob := &identity.Principal{ID: "p-bob", DisplayName: "Bob", Status: identity.StatusActive}
	if err := a.deps.Principals.CreatePrincipal(ctx, bob); err != nil {
		t.Fatalf("CreatePrincipal: %v", err)
	}

	const path = "/v1/console/admin/users/p-bob/roles"
	signed := a.signAsTheCLI(http.MethodPost, path, controlHost, []byte(`{"role":"user"}`))
	resp, body := a.send(http.MethodPost, path, controlHost, []byte(`{"role":"admin"}`), signed)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("a signature over one body was accepted with another: %d (%s)", resp.StatusCode, body)
	}
	roles, err := a.deps.Roles.RolesOf(ctx, bob.ID)
	if err != nil {
		t.Fatalf("RolesOf: %v", err)
	}
	if slices.Contains(roles, identity.RoleAdmin) {
		t.Errorf("Bob was made an administrator by a body nobody signed: roles = %v", roles)
	}

	// The control: the body that was signed goes through.
	resp, body = a.send(http.MethodPost, path, controlHost, []byte(`{"role":"user"}`),
		a.signAsTheCLI(http.MethodPost, path, controlHost, []byte(`{"role":"user"}`)))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("a correctly signed grant = %d (%s)", resp.StatusCode, body)
	}
}

func TestAnAdminSignatureMadeForAnotherServerIsRefused(t *testing.T) {
	// The CLI addressed qalum.attacker.example, which forwards what it was
	// sent to this server under this server's own name.
	a := newAdminClient(t, identity.RoleAdmin, identity.RoleUser)

	signed := a.signAsTheCLI(http.MethodGet, "/v1/console/admin/users", "qalum.attacker.example", nil)
	resp, body := a.send(http.MethodGet, "/v1/console/admin/users", controlHost, nil, signed)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("a signature made for another server was accepted here: %d (%s)", resp.StatusCode, body)
	}
}

func TestADeviceKeySignatureCannotBeRelayedToAnotherServer(t *testing.T) {
	// The server answers to 127.0.0.1. A second server, reached as localhost,
	// relays the Control Channel to it -- the shape of a deployment the client
	// was pointed at forwarding what the client signed for it.
	ls := startServer(t, func(c *config.Config) { c.Control.Host = "127.0.0.1" })
	ctx := context.Background()

	p := &identity.Principal{ID: "p-relay", DisplayName: "Relay victim", Status: identity.StatusActive}
	if err := ls.deps.Principals.CreatePrincipal(ctx, p); err != nil {
		t.Fatalf("CreatePrincipal: %v", err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	key, err := ls.deps.DeviceLogin.RegisterDirect(ctx, p.ID, pub, "victim-box", "")
	if err != nil {
		t.Fatalf("RegisterDirect: %v", err)
	}

	target, err := url.Parse(ls.base)
	if err != nil {
		t.Fatalf("parse base: %v", err)
	}
	relay := httptest.NewServer(httputil.NewSingleHostReverseProxy(target))
	t.Cleanup(relay.Close)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("upstream ok"))
	}))
	t.Cleanup(upstream.Close)

	// The challenge endpoint answers anyone who names a registered key, so a
	// relay can fetch one from the real server; asking the service directly
	// stands for that.
	connect := func(serverURL string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		established := make(chan struct{}, 1)
		result := make(chan error, 1)
		go func() {
			result <- client.DialAndRun(ctx, client.ConnectOptions{
				ServerURL: serverURL,
				DeviceKey: &client.DeviceKeyAuth{
					KeyID:      key.ID,
					PrivateKey: priv,
					Challenge: func(ctx context.Context, keyID string) ([]byte, error) {
						nonce, _, err := ls.deps.TunnelAuth.IssueChallenge(ctx, keyID)
						return nonce, err
					},
				},
				Upstream:      client.Upstream{Port: upstreamPort(t, upstream.URL), Protocol: "http"},
				Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
				OnEstablished: func(client.Established) { established <- struct{}{} },
			})
		}()
		select {
		case <-established:
			cancel()
			<-result
			return nil
		case err := <-result:
			if err == nil {
				err = errors.New("the channel ended before it was established")
			}
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	direct := "ws://" + strings.TrimPrefix(ls.base, "http://") + "/connect"
	if err := connect(direct); err != nil {
		t.Fatalf("the client could not reach the server by its own name: %v", err)
	}

	relayed := "ws://localhost:" + upstreamPortString(t, relay.URL) + "/connect"
	err = connect(relayed)
	if err == nil {
		t.Fatal("a signature made for localhost opened a channel on the server that answers to 127.0.0.1")
	}
	if !strings.Contains(err.Error(), "401") {
		t.Errorf("relayed upgrade failed for another reason than authentication: %v", err)
	}
}

// upstreamPortString is the port of an httptest URL, as text.
func upstreamPortString(t *testing.T, rawURL string) string {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse %q: %v", rawURL, err)
	}
	return u.Port()
}
