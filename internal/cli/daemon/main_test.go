package daemon

import (
	"os"
	"testing"
)

// TestMain guards against the re-exec.
//
// Spawn starts os.Executable() again with `__daemon`. Under `go test` that is
// this test binary, and without this branch the child is a second copy of the
// suite: it ignores the unknown argument, runs every test, and each test that
// spawns forks another copy. A single run left 672 processes behind before this
// existed.
//
// The child runs the real daemon body, which is also what makes the
// generation guard in Spawn observable: a daemon started this way carries
// QALUM_DAEMON_GENERATION=1 and will refuse to spawn in turn.
//
// This package's own tests drive the Daemon in-process rather than through
// Spawn, so EnvAllowTestSpawn is deliberately NOT set here — nothing in this
// package should be re-execing itself.
func TestMain(m *testing.M) {
	for _, arg := range os.Args[1:] {
		if arg == "__daemon" {
			os.Exit(RunHidden())
		}
	}
	os.Exit(m.Run())
}
