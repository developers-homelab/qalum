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
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/devicekey"
)

// withDeviceKey puts an approved key for server in the isolated config home,
// the way a completed `qalum login` leaves one.
func withDeviceKey(t *testing.T, server, keyID string) string {
	t.Helper()
	store := devicekey.NewStore(deviceKeyDir())
	key, err := store.Generate(server)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	key.KeyID = keyID
	if err := store.Save(key); err != nil {
		t.Fatalf("Save: %v", err)
	}
	return filepath.Join(deviceKeyDir(), server+".json")
}

func TestWhoamiSeesTheDeviceKeyLoginJustWrote(t *testing.T) {
	isolatedHome(t)
	if _, _, err := runCLI(t, "config", "server", "add", "work", "--host", "https://p.example.com"); err != nil {
		t.Fatalf("server add: %v", err)
	}
	withDeviceKey(t, "work", "c994780c6a12968c959c61a92a1afc31")

	out, _, err := runCLI(t, "whoami")
	if err != nil {
		t.Fatalf("whoami: %v", err)
	}
	if strings.Contains(out, "no credential") {
		t.Errorf("whoami says there is no credential while the device key is on disk:\n%s", out)
	}
	if !strings.Contains(out, "c994780c6a12") {
		t.Errorf("whoami does not name the key:\n%s", out)
	}
}

func TestWhoamiJSONNamesTheKindOfCredential(t *testing.T) {
	isolatedHome(t)
	if _, _, err := runCLI(t, "config", "server", "add", "work", "--host", "https://p.example.com"); err != nil {
		t.Fatalf("server add: %v", err)
	}
	withDeviceKey(t, "work", "abc123def456")

	out, _, err := runCLI(t, "whoami", "--json")
	if err != nil {
		t.Fatalf("whoami --json: %v", err)
	}
	var rows []struct {
		Server string `json:"server"`
		Stored bool   `json:"stored"`
		Kind   string `json:"kind"`
		KeyID  string `json:"key_id"`
	}
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("not JSON: %v (%s)", err, out)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	if !rows[0].Stored || rows[0].Kind != "device_key" || rows[0].KeyID != "abc123def456" {
		t.Errorf("row = %+v", rows[0])
	}
}

func TestDoctorSeesTheDeviceKey(t *testing.T) {
	isolatedHome(t)
	if _, _, err := runCLI(t, "config", "server", "add", "work", "--host", "https://p.example.com"); err != nil {
		t.Fatalf("server add: %v", err)
	}
	withDeviceKey(t, "work", "c994780c6a12968c959c61a92a1afc31")

	out, _, _ := runCLI(t, "doctor")
	if strings.Contains(out, "no credential stored") {
		t.Errorf("doctor warns about a missing credential while the device key is on disk:\n%s", out)
	}
}

func TestLogoutWithNothingToRemoveSaysSo(t *testing.T) {
	// devicekey.Store.Delete succeeds when there is no key, so logout took
	// that success for a removal: on a machine with no key it printed
	// "removed the device key" and "revoke it in the console" for a device
	// that never existed.
	isolatedHome(t)
	t.Setenv("QALUM_TOKEN", "")
	if _, _, err := runCLI(t, "config", "server", "add", "work", "--host", "https://p.example.com"); err != nil {
		t.Fatalf("server add: %v", err)
	}

	_, errOut, err := runCLI(t, "logout", "work")
	if err != nil {
		t.Fatalf("logout: %v", err)
	}
	if strings.Contains(errOut, "removed the device key") || strings.Contains(errOut, "revoke it in the console") {
		t.Errorf("logout reported removing a device key that was not there:\n%s", errOut)
	}
	if !strings.Contains(errOut, "no stored credential") {
		t.Errorf("logout does not say there was nothing to remove:\n%s", errOut)
	}
}
