//go:build integration

package commands

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/daemon"
)

func TestDaemonSourceMetadataAgreesForStoppedRunningStartAndAPI(t *testing.T) {
	// Each subtest gets its own config-scoped scratch daemon and never opens
	// the real user profile. Directory names deliberately include spaces.
	for _, name := range []string{"original source", "renamed source"} {
		t.Run(name, func(t *testing.T) {
			// A short base, not t.TempDir(): the test name in that path pushes
			// <home>/run/daemon.sock past the Unix socket limit (107 bytes on
			// Linux, 103 on macOS).
			base, err := os.MkdirTemp("", "pdsm")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(base) })
			home := filepath.Join(base, name)
			t.Setenv("QALUM_CONFIG_HOME", home)
			socket, err := daemon.DefaultSocketPath()
			if err != nil {
				t.Fatal(err)
			}
			check := func(label string, running bool, operation func() error) {
				t.Helper()
				text := captureCmdOut(t, operation)
				var got map[string]any
				if err := json.Unmarshal([]byte(text), &got); err != nil {
					t.Fatal(err)
				}
				if got["running"] != running || got["config_home"] != home || got["socket"] != socket {
					t.Fatalf("%s source metadata = %s", label, text)
				}
			}
			check("stopped", false, func() error { return daemonStatus(context.Background(), true) })
			if got := withRunningDaemon(t, stubConnected("unused", "unused.example.com")); got != socket {
				t.Fatalf("started socket %q != expected %q", got, socket)
			}
			check("running", true, func() error { return daemonStatus(context.Background(), true) })
			check("start existing", true, func() error { return daemonStart(context.Background(), true) })
			client, err := daemon.Connect(context.Background(), socket)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			info, err := client.Info(context.Background())
			if err != nil || info.ConfigHome != home || info.Socket != socket {
				t.Fatalf("API source = %+v, %v", info, err)
			}
		})
	}
}
