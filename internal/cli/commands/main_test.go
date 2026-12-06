package commands

import (
	"os"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/daemon"
)

// TestMain makes the re-exec real, and safe.
//
// daemon.Spawn restarts os.Executable() with a hidden `__daemon` argument
// (CD-010, §5.3). Under `go test` that executable is this test binary, so
// without the first branch below the child is a second copy of the suite — it
// ignores the unknown argument, runs every test again including the ones that
// spawn, and each of those spawns another. That is a fork bomb, and it is not
// hypothetical: it saturated a machine before this file existed.
//
// Answering the argument with the real daemon body turns the hazard into
// coverage: `daemon restart` in these tests goes through the same re-exec,
// socket bind and readiness handshake it uses in the product.
//
// Setting EnvAllowTestSpawn is the second half of the contract. Spawn refuses
// to re-exec anything named like a test binary unless it is set, so a package
// that forgets the branch above gets a clear error instead of a fork bomb. Set
// it only here, where the branch demonstrably exists.
func TestMain(m *testing.M) {
	for _, arg := range os.Args[1:] {
		if arg == "__daemon" {
			os.Exit(daemon.RunHidden())
		}
	}
	if err := os.Setenv(daemon.EnvAllowTestSpawn, "1"); err != nil {
		panic(err)
	}
	// Assertions below read English. Without this a developer whose system
	// locale is ja or zh-TW would see them fail for a reason that has nothing
	// to do with the change under test. QALUM_LANG is cleared rather than
	// set to en: set, it would outrank the saved setting and the tests of that
	// tier would be testing nothing.
	for _, k := range []string{"QALUM_LANG", "LC_ALL", "LC_MESSAGES", "LANG"} {
		if err := os.Unsetenv(k); err != nil {
			panic(err)
		}
	}
	// Nor may a test read the developer's own saved language. A test that calls
	// a renderer directly, without isolatedHome, resolves the language from the
	// config home, and the real one holds whatever `config lang` last wrote.
	home, err := os.MkdirTemp("", "qalum-test-home-")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("QALUM_CONFIG_HOME", home); err != nil {
		panic(err)
	}
	// Nor a local config from wherever the suite runs (CD-090): the search
	// starts in a directory with none, and tests that want one say where.
	config.LocalSearchDir = func() (string, error) { return home, nil }
	code := m.Run()
	_ = os.RemoveAll(home) // os.Exit skips defers
	os.Exit(code)
}
