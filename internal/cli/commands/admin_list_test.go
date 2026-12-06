//go:build integration

package commands

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/exitcode"
)

// admin_list_test.go covers CD-111: every admin listing is read to its last
// page, and the audit export to its last cursor. The commands used to print
// the first page and stop -- 50 users out of 61, exit 0, nothing said.

// pagingServer answers the console API with page(r) and records each request
// as "path?query".
func pagingServer(t *testing.T, page func(r *http.Request) (http.Header, string)) *[]string {
	t.Helper()
	var got []string
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/auth/devicekey/challenge", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"challenge":"` + base64.RawURLEncoding.EncodeToString(make([]byte, 32)) + `","expires_in_seconds":60}`))
	})
	mux.HandleFunc("/v1/console/", func(w http.ResponseWriter, r *http.Request) {
		got = append(got, strings.TrimPrefix(r.URL.Path, "/v1/console/")+"?"+r.URL.RawQuery)
		header, body := page(r)
		for k, v := range header {
			w.Header()[k] = v
		}
		if w.Header().Get("Content-Type") == "" {
			w.Header().Set("Content-Type", "application/json")
		}
		_, _ = w.Write([]byte(body))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	addServer(t, "work", srv.URL)
	withDeviceKey(t, "work", "some-key")
	return &got
}

// twoPages answers key with one item per page: "a" with a cursor, then "b".
func twoPages(key string) func(r *http.Request) (http.Header, string) {
	return func(r *http.Request) (http.Header, string) {
		if r.URL.Query().Get("cursor") == "" {
			return nil, `{"` + key + `":[{"id":"a"}],"next_cursor":"c2"}`
		}
		return nil, `{"` + key + `":[{"id":"b"}],"next_cursor":""}`
	}
}

func TestEveryAdminListingIsReadToItsLastPage(t *testing.T) {
	for _, tc := range []struct {
		args []string
		key  string
	}{
		{[]string{"admin", "user", "list"}, "users"},
		{[]string{"admin", "user", "pending"}, "pending"},
		{[]string{"admin", "role", "list"}, "roles"},
		{[]string{"admin", "devicekey", "list", "u1"}, "device_keys"},
		{[]string{"admin", "apikey", "list", "u1"}, "api_keys"},
		{[]string{"admin", "session", "list"}, "sessions"},
		{[]string{"admin", "session", "list", "--active"}, "connections"},
	} {
		isolatedHome(t)
		got := pagingServer(t, twoPages(tc.key))
		out, _, err := runCLI(t, append(tc.args, "--server", "work", "--json")...)
		if err != nil {
			t.Fatalf("%v: %v", tc.args, err)
		}
		var body map[string]json.RawMessage
		if err := json.Unmarshal([]byte(out), &body); err != nil {
			t.Fatalf("%v: output is not JSON: %v (%s)", tc.args, err, out)
		}
		var items []struct{ ID string }
		_ = json.Unmarshal(body[tc.key], &items)
		if len(items) != 2 || items[0].ID != "a" || items[1].ID != "b" {
			t.Errorf("%v printed %s, want both pages' items", tc.args, body[tc.key])
		}
		if string(body["next_cursor"]) != `""` {
			t.Errorf("%v printed next_cursor %s, want empty: the output is the whole list", tc.args, body["next_cursor"])
		}
		if len(*got) != 2 || !strings.Contains((*got)[0], "limit=200") || !strings.Contains((*got)[1], "cursor=c2") {
			t.Errorf("%v sent %v, want two requests at the largest page size, the second with the cursor", tc.args, *got)
		}
	}
}

func TestACursorReturnedTwiceIsAFailureNotALoop(t *testing.T) {
	isolatedHome(t)
	pagingServer(t, func(*http.Request) (http.Header, string) {
		return nil, `{"users":[{"id":"a"}],"next_cursor":"same"}`
	})
	_, _, err := runCLI(t, "admin", "user", "list", "--server", "work")
	assertExitCode(t, err, exitcode.Unspecified)
	if err == nil || !strings.Contains(err.Error(), "same page cursor") {
		t.Errorf("err = %v, want it to say the cursor repeated", err)
	}
}

func TestUserListStatusPendingAsksForPendingApproval(t *testing.T) {
	// Identity §6 names the value `pending`; the server's status is
	// `pending_approval`, and the flag used to pass `pending` through to a 400.
	isolatedHome(t)
	got := pagingServer(t, func(*http.Request) (http.Header, string) { return nil, `{"users":[],"next_cursor":""}` })
	if _, _, err := runCLI(t, "admin", "user", "list", "--status", "pending", "--server", "work"); err != nil {
		t.Fatalf("user list --status pending: %v", err)
	}
	if len(*got) != 1 || !strings.Contains((*got)[0], "status=pending_approval") {
		t.Errorf("sent %v, want status=pending_approval", *got)
	}
}

func TestSessionListUserFilterIsSentAsPrincipal(t *testing.T) {
	// --user is the flag; `principal` is the endpoint's parameter. Sent as
	// `user`, every filtered listing was refused as an unknown parameter.
	isolatedHome(t)
	got := pagingServer(t, func(*http.Request) (http.Header, string) { return nil, `{"sessions":[],"next_cursor":""}` })
	if _, _, err := runCLI(t, "admin", "session", "list", "--user", "u1", "--server", "work"); err != nil {
		t.Fatalf("session list --user: %v", err)
	}
	if len(*got) != 1 || !strings.Contains((*got)[0], "principal=u1") || strings.Contains((*got)[0], "user=") {
		t.Errorf("sent %v, want principal=u1 and no user=", *got)
	}
}

func TestAuditExportFollowsTheNextCursor(t *testing.T) {
	isolatedHome(t)
	got := pagingServer(t, func(r *http.Request) (http.Header, string) {
		h := http.Header{"Content-Type": {"application/x-ndjson"}}
		if r.URL.Query().Get("cursor") == "" {
			h.Set(headerNextCursor, "p2")
			h.Set(headerTruncated, "true")
			return h, "{\"id\":\"e1\"}\n"
		}
		return h, "{\"id\":\"e2\"}\n"
	})
	out, _, err := runCLI(t, "admin", "audit", "export", "--type", "x", "--server", "work")
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	if out != "{\"id\":\"e1\"}\n{\"id\":\"e2\"}\n" {
		t.Errorf("export wrote %q, want both pages in order", out)
	}
	if len(*got) != 2 || !strings.Contains((*got)[1], "cursor=p2") || !strings.Contains((*got)[1], "type=x") {
		t.Errorf("sent %v, want the second request to keep the filter and carry the cursor", *got)
	}
}

func TestAnExportCutShortWithoutACursorFails(t *testing.T) {
	// A server from before the cursor cuts at 10000 records and says only that
	// it did. What arrived is written, and the command still fails, so a
	// script cannot mistake part of the trail for all of it.
	isolatedHome(t)
	pagingServer(t, func(*http.Request) (http.Header, string) {
		return http.Header{"Content-Type": {"application/x-ndjson"}, headerTruncated: {"true"}}, "{\"id\":\"e1\"}\n"
	})
	out, _, err := runCLI(t, "admin", "audit", "export", "--server", "work")
	assertExitCode(t, err, exitcode.Unspecified)
	if out != "{\"id\":\"e1\"}\n" {
		t.Errorf("export wrote %q, want what the server did send", out)
	}
}
