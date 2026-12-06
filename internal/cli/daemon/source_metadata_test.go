package daemon

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigHomeMetadataUsesTheSameAbsoluteIdentityAsSocketScope(t *testing.T) {
	// This is path metadata only: neither relative directory exists, and no
	// user's profile or credential file is read or modified.
	var previousSocket string
	for _, relative := range []string{"source-one/../data one", "data two"} {
		t.Setenv("QALUM_CONFIG_HOME", relative)
		home, err := ConfigHomePath()
		want, _ := filepath.Abs(relative)
		if err != nil || !filepath.IsAbs(home) || home != want {
			t.Fatalf("config source = %q, %v, want %q", home, err, want)
		}
		scope, err := SocketScope()
		if err != nil {
			t.Fatal(err)
		}
		socket, err := DefaultSocketPath()
		// Windows names the pipe after the scope; on Linux and macOS the
		// socket lives inside the config home (CD-012), which identifies it.
		identifies := strings.Contains(socket, scope) || strings.HasPrefix(socket, home+string(filepath.Separator))
		if err != nil || !identifies || socket == previousSocket {
			t.Fatalf("socket %q does not identify source %q (scope %q): %v", socket, home, scope, err)
		}
		previousSocket = socket
		// Normalizing a relative override to the reported absolute source
		// preserves the socket, rather than silently selecting another home.
		t.Setenv("QALUM_CONFIG_HOME", home)
		absoluteSocket, err := DefaultSocketPath()
		if err != nil || absoluteSocket != socket {
			t.Fatalf("normalizing the reported home changed its socket: %q vs %q, %v", socket, absoluteSocket, err)
		}
	}
}
