//go:build integration

package commands

// credstate_test.go pins the answers three commands give to one question: what
// credential does this machine hold?
//
// They used to answer it three times over, each consulting only the token
// chain. `login` writes a device key and `connect` presents one, so a machine
// that had just logged in was told by `whoami` and `doctor` that it had no
// credential -- both advising the command the user had run a moment earlier --
// and `logout` reported nothing to remove while leaving the key that still
// opened tunnels on disk.

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestLogoutRemovesTheDeviceKey(t *testing.T) {
	// The credential logout is for. Leaving it behind meant a user who had
	// logged out kept opening tunnels afterwards, with the command reporting
	// that there had been nothing to remove. A server that cannot be reached
	// to revoke it does not keep it here either.
	isolatedHome(t)
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	if _, _, err := runCLI(t, "config", "server", "add", "work", "--host", gone.URL); err != nil {
		t.Fatalf("server add: %v", err)
	}
	path := withDeviceKey(t, "work", "c994780c6a12968c959c61a92a1afc31")

	_, errOut, err := runCLI(t, "logout", "work")
	if err != nil {
		t.Fatalf("logout: %v", err)
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatalf("the device key is still at %s after logout", path)
	}
	if strings.Contains(errOut, "no stored credential") {
		t.Errorf("logout said there was nothing to remove:\n%s", errOut)
	}
	// Removing the key locally is not the same as revoking it on the server,
	// and saying so is the difference between "logged out" and "this machine
	// can no longer connect".
	if !strings.Contains(errOut, "could not revoke") || !strings.Contains(errOut, "revoke it in the console") {
		t.Errorf("logout does not say the key is still live on the server:\n%s", errOut)
	}

	out, _, _ := runCLI(t, "whoami")
	if !strings.Contains(out, "no credential") {
		t.Errorf("whoami still reports a credential after logout:\n%s", out)
	}
}
