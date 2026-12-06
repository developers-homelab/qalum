//go:build integration

package commands

import (
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/interactive"
)

// admin_user_cmds_test.go covers `admin user modify` and `admin user
// set-password`, the CLI side of the console's account editing (CN-025..027).

// recordingAdminServer answers every console request 200 and records each one
// as "METHOD path body".
func recordingAdminServer(t *testing.T) *[]string {
	t.Helper()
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
		_, _ = w.Write([]byte(`{"revoked_sessions":1}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	addServer(t, "work", srv.URL)
	withDeviceKey(t, "work", "some-key")
	return &got
}

func TestModifyChangesTheDisplayName(t *testing.T) {
	isolatedHome(t)
	got := recordingAdminServer(t)
	if _, err := runCmdWithInput(t, "", "admin", "user", "modify", "u1", "--display-name", "Alice Liddell", "--server", "work"); err != nil {
		t.Fatalf("modify: %v", err)
	}
	want := `PATCH /v1/console/admin/users/u1 {"display_name":"Alice Liddell"}`
	if len(*got) != 1 || (*got)[0] != want {
		t.Fatalf("sent %v, want %q", *got, want)
	}
}

func TestModifyWithNothingToChangeSendsNothing(t *testing.T) {
	isolatedHome(t)
	got := recordingAdminServer(t)
	_, err := runCmdWithInput(t, "", "admin", "user", "modify", "u1", "--server", "work")
	assertExitCode(t, err, exitcode.UsageConfigError)
	if err == nil || !strings.Contains(err.Error(), "--display-name") {
		t.Errorf("err = %v, want it to name --display-name", err)
	}
	if len(*got) != 0 {
		t.Errorf("sent %v; a modify with nothing to change reached the server", *got)
	}
}

// A script supplies the password on stdin, with --force because nobody is
// there to confirm. It goes in the body, never in the URL.
func TestSetPasswordReadsItFromStdin(t *testing.T) {
	isolatedHome(t)
	got := recordingAdminServer(t)
	out, err := runCmdWithInput(t, "a-new-passphrase\r\n", "admin", "user", "set-password", "u1", "--force", "--server", "work")
	if err != nil {
		t.Fatalf("set-password: %v\n%s", err, out)
	}
	want := `PUT /v1/console/admin/users/u1/password {"new_password":"a-new-passphrase"}`
	if len(*got) != 1 || (*got)[0] != want {
		t.Fatalf("sent %v, want %q", *got, want)
	}
	if strings.Contains(out, "a-new-passphrase") {
		t.Errorf("the password was echoed:\n%s", out)
	}
}

func TestSetPasswordWithNoPasswordSendsNothing(t *testing.T) {
	isolatedHome(t)
	got := recordingAdminServer(t)
	_, err := runCmdWithInput(t, "", "admin", "user", "set-password", "u1", "--force", "--server", "work")
	assertExitCode(t, err, exitcode.UsageConfigError)
	if len(*got) != 0 {
		t.Errorf("sent %v with no password given", *got)
	}
}

// CD-032: it signs somebody out everywhere, so without --force it asks, and
// with nobody to ask it refuses before anything is sent.
func TestSetPasswordIsConfirmedLikeTheOtherCommandsThatCutSomebodyOff(t *testing.T) {
	isolatedHome(t)
	got := recordingAdminServer(t)
	_, err := runCmdWithInput(t, "a-new-passphrase\n", "admin", "user", "set-password", "u1", "--server", "work")
	var refused *interactive.DestructiveWithoutForceError
	if !errors.As(err, &refused) {
		t.Fatalf("err = %v, want the CD-032 refusal", err)
	}
	if len(*got) != 0 {
		t.Fatalf("sent %v before the refusal", *got)
	}

	out, _ := runCmdWithInput(t, "n\n", "--interactive", "admin", "user", "set-password", "u1", "--server", "work")
	if !strings.Contains(out, `set a new password for user "u1"?`) {
		t.Errorf("the question was not asked:\n%s", out)
	}
	if len(*got) != 0 {
		t.Fatalf("sent %v after the answer no", *got)
	}

	// Yes, then the password, on the same input: the confirmation must not
	// swallow the line after it.
	if _, err := runCmdWithInput(t, "y\na-new-passphrase\n", "--interactive", "admin", "user", "set-password", "u1", "--server", "work"); err != nil {
		t.Fatalf("set-password after yes: %v", err)
	}
	want := `PUT /v1/console/admin/users/u1/password {"new_password":"a-new-passphrase"}`
	if len(*got) != 1 || (*got)[0] != want {
		t.Fatalf("sent %v, want %q", *got, want)
	}
}
