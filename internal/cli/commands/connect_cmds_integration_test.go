//go:build integration

package commands

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/daemon"
)

func TestDoctorDetectsAProtocolMismatch(t *testing.T) {
	// CD-042: on a protocol mismatch, doctor names the mismatch and the
	// corrective command. The raw symptom — a TLS handshake failure, or HTTP
	// parsing binary data — is not interpretable by most users.
	isolatedHome(t)
	ln := plainHTTPListener(t)
	defer ln.Close()

	st := config.DefaultState()
	_ = st.AddServer(config.ServerEntry{Name: "work", Host: "control.example.com"})
	_ = st.AddConnection(config.ConnectionEntry{
		Name: "demo", App: "demo",
		ServicePort: listenerPort(t, ln), ServiceProtocol: "https",
	})
	if err := config.Save(st); err != nil {
		t.Fatalf("Save: %v", err)
	}

	out := captureStdout(t, func() { _, _ = runCmd(t, "doctor", "--json") })
	var checks []struct {
		Check   string `json:"check"`
		Status  string `json:"status"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal([]byte(out), &checks); err != nil {
		t.Fatalf("doctor output is not JSON: %v (%s)", err, out)
	}
	for _, c := range checks {
		if strings.HasPrefix(c.Check, "connection:demo") &&
			strings.Contains(strings.ToLower(c.Message), "protocol") {
			return
		}
	}
	t.Fatalf("doctor did not report the protocol mismatch for a plain-HTTP port configured as https (CD-042); checks = %+v", checks)
}

func plainHTTPListener(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			// Read the request before answering, the way a server does.
			// Writing and hanging up without reading provokes a reset that can
			// discard the response, and then the probe reports "could not
			// tell" about a listener that is perfectly fine.
			go func(c net.Conn) {
				defer c.Close()
				_ = c.SetReadDeadline(time.Now().Add(time.Second))
				buf := make([]byte, 1024)
				_, _ = c.Read(buf)
				_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n"))
			}(c)
		}
	}()
	return ln
}

func listenerPort(t *testing.T, ln net.Listener) int {
	t.Helper()
	addr := ln.Addr().String()
	i := strings.LastIndex(addr, ":")
	if i < 0 {
		t.Fatalf("no port in %q", addr)
	}
	port := 0
	for _, ch := range addr[i+1:] {
		port = port*10 + int(ch-'0')
	}
	return port
}

func TestDoctorDoesNotEstablishATunnel(t *testing.T) {
	// CD-041: connection checks MUST NOT establish a tunnel. Probing the local
	// port and detecting a protocol mismatch requires no server contact, so a
	// doctor run against an unreachable server must still finish.
	isolatedHome(t)
	st := config.DefaultState()
	_ = st.AddServer(config.ServerEntry{Name: "work", Host: "203.0.113.9:9"})
	_ = st.AddConnection(config.ConnectionEntry{Name: "demo", App: "demo", ServicePort: 1})
	if err := config.Save(st); err != nil {
		t.Fatalf("Save: %v", err)
	}

	done := make(chan struct{})
	go func() {
		_, _ = runCmd(t, "doctor", "--json")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("doctor did not finish against an unreachable server; it is contacting the network (CD-041)")
	}
}

func TestDoctorDaemonCheckReportsAStaleSocket(t *testing.T) {
	// CD-040 puts "stale socket present" in doctor's scope, and §3.5 has
	// doctor report it with the corrective command rather than remove it.
	if runtime.GOOS == "windows" {
		t.Skip("a named pipe cannot go stale: it exists only while its server holds it")
	}
	isolatedHome(t)
	// A short config home keeps `<home>/run/daemon.sock` inside sun_path on
	// macOS too.
	dir, err := os.MkdirTemp("", "pth")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("QALUM_CONFIG_HOME", dir)
	if err := os.MkdirAll(filepath.Join(dir, "run"), 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	// The path this config home's daemon uses, so the test cannot drift from
	// how the product finds it.
	sock, err := daemon.DefaultSocketPath()
	if err != nil {
		t.Fatalf("DefaultSocketPath: %v", err)
	}
	// What a crashed daemon leaves: a real socket with nothing listening.
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ln.SetUnlinkOnClose(false)
	_ = ln.Close()

	got := doctorDaemonCheck()
	if got.Status != "warn" || !strings.Contains(got.Message, "stale") || !strings.Contains(got.Message, "restart") {
		t.Fatalf("check = %+v, want a warning naming the stale socket and the corrective command (CD-040)", got)
	}
	if _, err := os.Stat(sock); err != nil {
		t.Fatalf("doctor removed the stale socket (stat: %v); it reports and does not act (§3.5)", err)
	}
}

func TestDoctorProtocolCheckSkipsAPortNothingIsOn(t *testing.T) {
	// Nothing listening is a different fault, already reported elsewhere; it
	// is not a protocol question.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	if _, ok := doctorProtocolCheck("connection:demo", config.ConnectionEntry{
		Name: "demo", ServicePort: port, ServiceProtocol: "http",
	}); ok {
		t.Fatal("a closed port produced a protocol check")
	}
}

func TestDoctorProtocolCheckConfirmsAMatchingPlainPort(t *testing.T) {
	ln := plainHTTPListener(t)
	defer ln.Close()

	got, ok := doctorProtocolCheck("connection:demo", config.ConnectionEntry{
		Name: "demo", ServicePort: listenerPort(t, ln), ServiceProtocol: "http",
	})
	if !ok {
		t.Fatal("no protocol check for a live port")
	}
	if got.Status != "ok" {
		t.Fatalf("check = %+v, want ok for a plain port configured as http", got)
	}
}

func TestPortSpeaksTLSIsFalseForAPlainPort(t *testing.T) {
	ln := plainHTTPListener(t)
	defer ln.Close()
	addr := fmt.Sprintf("127.0.0.1:%d", listenerPort(t, ln))
	if portSpeaksTLS(addr, false) {
		t.Fatal("a plain HTTP port was reported as speaking TLS")
	}
}

func TestPortSpeaksTLSIsFalseForADeadPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	if portSpeaksTLS(addr, false) {
		t.Fatal("a closed port was reported as speaking TLS")
	}
}
