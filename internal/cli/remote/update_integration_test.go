//go:build integration

package remote

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"testing"
)

const remoteLockChildEnv = "QALUM_REMOTE_LOCK_CHILD"

// TestRemoteLockHelperProcess is the child of the test below: it runs only
// when that test starts it, and excludes its connections one Update at a time.
func TestRemoteLockHelperProcess(t *testing.T) {
	id := os.Getenv(remoteLockChildEnv)
	if id == "" {
		return
	}
	for i := 0; i < 20; i++ {
		name := fmt.Sprintf("p%s-%02d", id, i)
		if _, err := SetGlobalAllowed(name, "work", false); err != nil {
			t.Fatalf("SetGlobalAllowed: %v", err)
		}
	}
}

// Several processes changing remote.json at once -- `qalum remote
// disallow|manage` and the daemon API, in life -- lose none of each other's
// changes: its lock is across processes, as the config's is (D3).
func TestRemoteJSONUpdatesFromSeveralProcessesLoseNoChange(t *testing.T) {
	if os.Getenv(remoteLockChildEnv) != "" {
		t.Skip("child")
	}
	home := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const procs = 4
	cmds := make([]*exec.Cmd, procs)
	for i := range cmds {
		c := exec.Command(exe, "-test.run=^TestRemoteLockHelperProcess$", "-test.count=1")
		c.Env = append(os.Environ(), "QALUM_CONFIG_HOME="+home, remoteLockChildEnv+"="+strconv.Itoa(i))
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		cmds[i] = c
	}
	for _, c := range cmds {
		if err := c.Wait(); err != nil {
			t.Fatalf("child: %v", err)
		}
	}
	t.Setenv("QALUM_CONFIG_HOME", home)
	f, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Excluded) != procs*20 {
		t.Fatalf("%d of %d changes survived", len(f.Excluded), procs*20)
	}
}
