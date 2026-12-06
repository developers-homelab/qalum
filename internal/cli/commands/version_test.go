package commands

import (
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/daemon"
)

// The binary has one version. `qalum version` prints commands.version and
// the daemon's GET /version reports daemon.Version; they must be the same
// value, so a build that sets nothing (go build) does not make the desktop app
// see a daemon of "another" version.
func TestTheDaemonReportsTheCLIsVersion(t *testing.T) {
	if daemon.Version != version {
		t.Fatalf("daemon.Version = %q, commands.version = %q: one binary, two versions", daemon.Version, version)
	}
}
