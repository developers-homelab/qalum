//go:build integration

package commands

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/interactive"
)

// --- CD-032: the destructive admin commands ---

// destructiveAdmin is every admin command that removes or cuts off something
// the server cannot give back by itself.
var destructiveAdmin = []struct {
	args     []string
	question string
}{
	{[]string{"admin", "user", "delete", "u1"}, `delete user "u1"?`},
	{[]string{"admin", "user", "suspend", "u1"}, `suspend user "u1"?`},
	{[]string{"admin", "user", "reject", "u1"}, `reject the registration of "u1"?`},
	{[]string{"admin", "role", "revoke", "u1", "admin"}, `remove role "admin" from user "u1"?`},
	{[]string{"admin", "devicekey", "revoke", "u1", "k1"}, `revoke device key "k1" of user "u1"?`},
	{[]string{"admin", "apikey", "revoke", "u1", "k1"}, `revoke API key "k1" of user "u1"?`},
}

// countingServer answers every request 401, the way a server refuses an
// unknown key, and counts what reached it.
func countingServer(t *testing.T) *int {
	t.Helper()
	hits := new(int)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*hits++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized","code":401,"message":"unknown key"}`))
	}))
	t.Cleanup(srv.Close)
	addServer(t, "work", srv.URL)
	withDeviceKey(t, "work", "some-key")
	return hits
}

func TestDestructiveAdminRefusesWithoutForceWhenNobodyCanBeAsked(t *testing.T) {
	for _, tc := range destructiveAdmin {
		isolatedHome(t)
		hits := countingServer(t)
		_, err := runCmdWithInput(t, "y\n", append(tc.args, "--server", "work")...)
		var refused *interactive.DestructiveWithoutForceError
		if !errors.As(err, &refused) {
			t.Errorf("%v: err = %v, want the CD-032 refusal", tc.args, err)
			continue
		}
		assertExitCode(t, err, exitcode.UsageConfigError)
		if *hits != 0 {
			t.Errorf("%v: %d request(s) reached the server before the refusal", tc.args, *hits)
		}
	}
}

func TestDestructiveAdminAsksFirstAndSendsNothingOnNo(t *testing.T) {
	for _, tc := range destructiveAdmin {
		isolatedHome(t)
		hits := countingServer(t)
		out, err := runCmdWithInput(t, "n\n", append([]string{"--interactive"}, append(tc.args, "--server", "work")...)...)
		if !strings.Contains(out, tc.question) || !strings.Contains(out, "[y/N]") {
			t.Errorf("%v: want %q asked:\n%s", tc.args, tc.question, out)
		}
		if err == nil || err.Error() != "cancelled; nothing was sent to the server" {
			t.Errorf("%v: err = %v, want the cancellation", tc.args, err)
			continue
		}
		assertExitCode(t, err, exitcode.Unspecified)
		if *hits != 0 {
			t.Errorf("%v: %d request(s) reached the server after a no", tc.args, *hits)
		}
	}
}

func TestDestructiveAdminGoesAheadOnYesOrForce(t *testing.T) {
	for _, tc := range destructiveAdmin {
		for _, run := range [][]string{
			append([]string{"--interactive"}, append(tc.args, "--server", "work")...), // answered yes
			append(append([]string{}, tc.args...), "--server", "work", "--force"),     // nobody to ask
		} {
			isolatedHome(t)
			hits := countingServer(t)
			out, err := runCmdWithInput(t, "y\n", run...)
			if *hits == 0 {
				t.Errorf("%v: nothing reached the server (err = %v)", run, err)
			}
			// The server refuses the key, so the command ends as that refusal.
			assertExitCode(t, err, exitcode.AuthFailed)
			if strings.Contains(run[len(run)-1], "force") && strings.Contains(out, "[y/N]") {
				t.Errorf("%v: --force still asked:\n%s", run, out)
			}
		}
	}
}
