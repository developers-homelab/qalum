//go:build integration

package commands

import (
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The custom-role commands (roles:write) send what the console API takes:
// create posts the name and an optional description, update patches only the
// flags given, delete removes the role by name.
func TestTheCustomRoleCommandsReachTheRoleRoutes(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"admin", "role", "create", "ops"}, `POST /v1/console/admin/roles {"name":"ops"}`},
		{[]string{"admin", "role", "create", "ops", "--description", "on call"},
			`POST /v1/console/admin/roles {"description":"on call","name":"ops"}`},
		{[]string{"admin", "role", "update", "ops", "--name", "operators"},
			`PATCH /v1/console/admin/roles/ops {"name":"operators"}`},
		{[]string{"admin", "role", "update", "ops", "--description", ""},
			`PATCH /v1/console/admin/roles/ops {"description":""}`},
		{[]string{"admin", "role", "update", "on call", "--name", "x"},
			`PATCH /v1/console/admin/roles/on%20call {"name":"x"}`},
		{[]string{"admin", "role", "delete", "ops", "--force"}, `DELETE /v1/console/admin/roles/ops `},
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
			_, _ = w.Write([]byte(`{}`))
		})
		srv := httptest.NewServer(mux)

		isolatedHome(t)
		addServer(t, "work", srv.URL)
		withDeviceKey(t, "work", "some-key")
		_, _, err := runCLI(t, append(tc.args, "--server", "work")...)
		srv.Close()
		if err != nil {
			t.Errorf("%v: %v", tc.args, err)
		}
		if len(got) != 1 || got[0] != tc.want {
			t.Errorf("%v sent %v, want %q", tc.args, got, tc.want)
		}
	}
}

// update with nothing to change is a usage error, and sends nothing.
func TestUpdatingARoleWithNothingToChangeSendsNothing(t *testing.T) {
	var calls int
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/console/", func(w http.ResponseWriter, r *http.Request) { calls++ })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	isolatedHome(t)
	addServer(t, "work", srv.URL)
	withDeviceKey(t, "work", "some-key")
	if _, _, err := runCLI(t, "admin", "role", "update", "ops", "--server", "work"); err == nil {
		t.Error("update with no flags succeeded")
	}
	if calls != 0 {
		t.Errorf("sent %d requests, want none", calls)
	}
}
