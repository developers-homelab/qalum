//go:build integration

package config

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"testing"
)

const lockChildEnv = "QALUM_CONFIG_LOCK_CHILD"

// TestConfigLockHelperProcess is the child of the test below: it runs only
// when that test starts it, and adds its connections one Update at a time.
func TestConfigLockHelperProcess(t *testing.T) {
	id := os.Getenv(lockChildEnv)
	if id == "" {
		return
	}
	for i := 0; i < 20; i++ {
		name := fmt.Sprintf("p%s-%02d", id, i)
		if err := Update(func(s *State) error {
			return s.AddConnection(ConnectionEntry{Name: name, ServicePort: 3000})
		}); err != nil {
			t.Fatalf("Update: %v", err)
		}
	}
}

// Several processes changing the config at once -- the CLI and the daemon, in
// life -- lose none of each other's changes: the lock is across processes, not
// only goroutines.
func TestUpdatesFromSeveralProcessesLoseNoChange(t *testing.T) {
	if os.Getenv(lockChildEnv) != "" {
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
		c := exec.Command(exe, "-test.run=^TestConfigLockHelperProcess$", "-test.count=1")
		c.Env = append(os.Environ(), "QALUM_CONFIG_HOME="+home, lockChildEnv+"="+strconv.Itoa(i))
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
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Connections) != procs*20 {
		t.Fatalf("%d of %d changes survived", len(got.Connections), procs*20)
	}
}
