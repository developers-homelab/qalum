package commands

import (
	"path/filepath"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
)

func TestLoginRequiresAServerArgument(t *testing.T) {
	isolatedHome(t)
	if _, err := runCmd(t, "login"); err == nil {
		t.Fatal("login succeeded with no server argument")
	}
}

func TestLoginRejectsAServerWithNoHost(t *testing.T) {
	isolatedHome(t)
	st := config.DefaultState()
	// Written straight in: AddServer refuses an empty host, but a configuration
	// edited by hand can still hold one.
	st.Servers["work"] = config.ServerEntry{Name: "work"}
	if err := config.Save(st); err != nil {
		t.Fatalf("Save: %v", err)
	}

	_, err := runCmd(t, "login", "work")
	if err == nil {
		t.Fatal("login proceeded against a server with no host")
	}
	assertExitCode(t, err, exitcode.UsageConfigError)
}

func TestLoginHasTheDocumentedFlags(t *testing.T) {
	// AUTH-010 removed --device and -u: there is no device authorization
	// grant to choose, and a password does not open a tunnel (AUTH-001).
	c := newLoginCmd()
	for _, name := range []string{"label", "no-browser", "qrcode", "timeout", "new-key"} {
		if c.Flags().Lookup(name) == nil {
			t.Errorf("login has no --%s flag", name)
		}
	}
	for _, gone := range []string{"device", "user"} {
		if c.Flags().Lookup(gone) != nil {
			t.Errorf("login still has --%s; AUTH-010 removed that path", gone)
		}
	}
}

func TestTheKeyLivesUnderTheConfigHome(t *testing.T) {
	// One config home is the whole footprint: a user clearing it clears the
	// credential too, rather than leaving a key file behind that authenticates
	// against a server they thought they had logged out of.
	isolatedHome(t)
	home, err := config.Home()
	if err != nil {
		t.Fatalf("Home: %v", err)
	}
	if got := deviceKeyDir(); got != filepath.Join(home, "keys") {
		t.Errorf("key directory = %q, want %q", got, filepath.Join(home, "keys"))
	}
}
