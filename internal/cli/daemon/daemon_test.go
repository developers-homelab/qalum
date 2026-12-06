package daemon

import (
	"runtime"
	"strings"
	"testing"
)

func TestTheSocketPathIsScopedToTheConfigHome(t *testing.T) {
	// CD-010 scopes the daemon to a config home. Without the home in the
	// socket name, two homes on one machine share a daemon, and each sees the
	// other's tunnels in `ps`.
	t.Setenv("QALUM_CONFIG_HOME", testConfigHome("home-a"))
	a, err := DefaultSocketPath()
	if err != nil {
		t.Fatalf("DefaultSocketPath: %v", err)
	}
	t.Setenv("QALUM_CONFIG_HOME", testConfigHome("home-b"))
	b, err := DefaultSocketPath()
	if err != nil {
		t.Fatalf("DefaultSocketPath: %v", err)
	}
	if a == b {
		t.Fatalf("two config homes produced one socket path: %s", a)
	}
}

func TestTheSocketPathIsStableForOneConfigHome(t *testing.T) {
	// The corollary: the same home must resolve to the same socket every time,
	// or a second `connect` would start a second daemon instead of finding the
	// first.
	t.Setenv("QALUM_CONFIG_HOME", testConfigHome("home-a"))
	first, err := DefaultSocketPath()
	if err != nil {
		t.Fatalf("DefaultSocketPath: %v", err)
	}
	second, err := DefaultSocketPath()
	if err != nil {
		t.Fatalf("DefaultSocketPath: %v", err)
	}
	if first != second {
		t.Fatalf("DefaultSocketPath is not stable: %s then %s", first, second)
	}
}

// testConfigHome builds an absolute config home path for the platform under test.
func testConfigHome(name string) string {
	if runtime.GOOS == "windows" {
		return `C:\qalum-test\` + name
	}
	return "/tmp/qalum-test/" + name
}

func TestAChildInheritsTheNextGeneration(t *testing.T) {
	// The stamp has to actually reach the child, or the guard above never
	// fires where it matters.
	env := childEnv()
	var found string
	for _, kv := range env {
		if strings.HasPrefix(kv, envGeneration+"=") {
			found = kv
		}
	}
	if found != envGeneration+"=1" {
		t.Fatalf("child env carries %q, want %s=1", found, envGeneration)
	}
	// And exactly once: a duplicated key is resolved by the platform, not by
	// us, so the guard would depend on which copy won.
	n := 0
	for _, kv := range env {
		if strings.HasPrefix(kv, envGeneration+"=") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("child env carries %d generation entries, want 1", n)
	}
}
