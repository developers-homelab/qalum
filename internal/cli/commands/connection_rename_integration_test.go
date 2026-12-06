//go:build integration

package commands

import (
	"context"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
)

// With a daemon running, `config connection rename` asks it whether a tunnel
// runs under the name, and refuses while one does: the tunnel would go on
// under a name no saved connection has.
func TestRenameIsRefusedWhileATunnelRunsUnderTheName(t *testing.T) {
	withTempConfig(t, func() {
		t.Setenv("QALUM_NO_INTERACTIVE", "1")
		state, _ := config.Load()
		_ = state.AddConnection(config.ConnectionEntry{Name: "web", ServicePort: 8080})
		_ = state.AddConnection(config.ConnectionEntry{Name: "idle", ServicePort: 8081})
		_ = config.Save(state)

		sock := withRunningDaemon(t, stubConnected("web", "web.tunnel.example.com"))
		openTunnel(t, sock, "web", "web", 8080)

		_, err := runCmd(t, "config", "connection", "rename", "web", "shop")
		if codeOf(err) != exitcode.UsageConfigError || !strings.Contains(err.Error(), "qalum disconnect web") {
			t.Fatalf("rename under a running tunnel = %v (code %d), want exit 2 naming disconnect", err, codeOf(err))
		}
		if _, ok := loadState(t).Connections["web"]; !ok {
			t.Fatal("renamed although the tunnel runs")
		}

		// Another connection, with the daemon there, renames.
		captureStdout(t, func() { mustRun(t, "config", "connection", "rename", "idle", "spare") })

		if err := disconnectOne(context.Background(), "web"); err != nil {
			t.Fatal(err)
		}
		captureStdout(t, func() { mustRun(t, "config", "connection", "rename", "web", "shop") })
		st := loadState(t)
		if _, ok := st.Connections["shop"]; !ok {
			t.Fatalf("connections after disconnect and rename = %+v", st.Connections)
		}
	})
}
