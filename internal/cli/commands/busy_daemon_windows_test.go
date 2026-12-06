//go:build windows && integration

package commands

import (
	"strings"
	"testing"

	"github.com/Microsoft/go-winio"
	"github.com/developers-homelab/qalum/internal/cli/daemon"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
)

func TestABusyDaemonIsAnErrorNotAnEmptyList(t *testing.T) {
	// A daemon that holds its pipe and does not answer in time is still a
	// daemon, with its tunnels. ps used to report it as not running -- an
	// empty table, exit 0 -- while connect, which waits longer, reached it
	// and refused to reopen the tunnel it held.
	withTempConfig(t, func() {
		sock, err := daemon.DefaultSocketPath()
		if err != nil {
			t.Fatal(err)
		}
		ln, err := winio.ListenPipe(sock, nil) // holds the name; nothing accepts
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		t.Cleanup(func() { _ = ln.Close() })

		for _, tc := range []struct {
			args []string
			want string
		}{
			{[]string{"ps"}, "did not answer in time"},
			{[]string{"--lang", "zh-TW", "daemon", "status"}, "沒有及時回應"},
		} {
			stdout, _, err := runCLI(t, tc.args...)
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), sock) {
				t.Errorf("%v: error = %v, want it to contain %q and %s", tc.args, err, tc.want, sock)
			}
			if got := exitCodeOf(err); got != exitcode.Unspecified {
				t.Errorf("%v: exit code = %d, want %d", tc.args, got, exitcode.Unspecified)
			}
			if strings.Contains(stdout, "NAME") {
				t.Errorf("%v: printed a table for a daemon it could not ask: %q", tc.args, stdout)
			}
		}
	})
}
