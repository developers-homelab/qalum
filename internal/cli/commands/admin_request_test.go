//go:build integration

package commands

import (
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/exitcode"
)

// The revoke commands reach the route that revokes that kind of key. `admin
// devicekey revoke` used to send its request to the route of the credential
// AUTH-001 replaced, where no device key is ever found: every revocation came
// back "no such device". The tests of the time counted requests and never
// looked at where they went.
func TestTheRevokeCommandsReachTheirKeysRoute(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"admin", "devicekey", "revoke", "u1", "k1"}, "DELETE /v1/console/admin/users/u1/devicekeys/k1 "},
		{[]string{"admin", "apikey", "revoke", "u1", "k1"}, "DELETE /v1/console/admin/users/u1/apikeys/k1 "},
		// The reason goes in the body, never in the query string, which lands
		// in access logs.
		{[]string{"admin", "devicekey", "revoke", "u1", "k1", "--reason", "lost laptop"},
			`DELETE /v1/console/admin/users/u1/devicekeys/k1 {"reason":"lost laptop"}`},
		{[]string{"admin", "apikey", "revoke", "u1", "k1", "--reason", "rotated"},
			`DELETE /v1/console/admin/users/u1/apikeys/k1 {"reason":"rotated"}`},
	} {
		var got []string
		mux := http.NewServeMux()
		mux.HandleFunc("/v1/auth/devicekey/challenge", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"challenge":"` + base64.RawURLEncoding.EncodeToString(make([]byte, 32)) + `","expires_in_seconds":60}`))
		})
		mux.HandleFunc("/v1/console/", func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			got = append(got, r.Method+" "+r.URL.RequestURI()+" "+string(body))
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"revoked":"k1"}`))
		})
		srv := httptest.NewServer(mux)

		isolatedHome(t)
		addServer(t, "work", srv.URL)
		withDeviceKey(t, "work", "some-key")
		_, _, err := runCLI(t, append(tc.args, "--server", "work", "--force")...)
		srv.Close()
		if err != nil {
			t.Errorf("%v: %v", tc.args, err)
		}
		if len(got) != 1 || got[0] != tc.want {
			t.Errorf("%v sent %v, want %q", tc.args, got, tc.want)
		}
	}
}

func TestAnAdminCommandWithARevokedKeyIsAnAuthenticationFailure(t *testing.T) {
	// The server refuses to issue a challenge for an unknown or revoked key.
	// That is the credential's problem (exit 3), not an unreachable server
	// (exit 4) -- a script retrying on 4 would retry forever.
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/auth/devicekey/challenge", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized","code":401,"message":"this device key is not registered or has been revoked; run qalum login again"}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	isolatedHome(t)
	addServer(t, "work", srv.URL)
	withDeviceKey(t, "work", "revoked-key")

	_, _, err := runCLI(t, "admin", "role", "list", "--server", "work")
	assertExitCode(t, err, exitcode.AuthFailed)
}

func TestAnAdminCommandTheServerCannotAnswerYetIsRetryable(t *testing.T) {
	// A 503 from the challenge endpoint says nothing about the key.
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/auth/devicekey/challenge", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":"unavailable","code":503,"message":"the server cannot reach a service it needs; try again shortly"}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	isolatedHome(t)
	addServer(t, "work", srv.URL)
	withDeviceKey(t, "work", "some-key")

	_, _, err := runCLI(t, "admin", "role", "list", "--server", "work")
	assertExitCode(t, err, exitcode.ServerUnreachable)
}
