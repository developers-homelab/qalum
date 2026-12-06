//go:build integration

package commands

import (
	"bytes"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/config"
)

// connect_protocol_warning_test.go is the CD-042 regression for the half that
// was missing.
//
// CD-042 names two commands: doctor AND the first connect attempt must both
// report a protocol mismatch and the corrective command. doctor did it well --
//
//	✗ connection:mm2:protocol: protocol mismatch: 127.0.0.1:18090 is
//	  configured as https but answers plain HTTP; run qalum config
//	  connection modify mm2 --service-protocol http
//
// -- and connect said nothing at all: exit 0 and the ordinary established
// block, leaving the user to work out why every request through their new
// tunnel fails.
//
// The command-level proof belongs to the acceptance run, which drives the real
// binary against a real upstream. What is checked here is the sentence and the
// conditions it appears under.

// plainHTTPUpstream returns the port of a listener speaking plain HTTP.
func plainHTTPUpstream(t *testing.T) int {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(srv.Close)
	_, portStr, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatalf("split %s: %v", srv.URL, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatalf("port %q: %v", portStr, err)
	}
	return port
}

func TestConnectNamesAProtocolMismatchAndTheFix(t *testing.T) {
	port := plainHTTPUpstream(t)
	conn := config.ConnectionEntry{
		Name:            "mm",
		ServicePort:     port,
		ServiceProtocol: "https", // declared https, answers plain HTTP
	}

	var out bytes.Buffer
	warnProtocolMismatch(&out, conn)

	got := out.String()
	if got == "" {
		t.Fatal("connect said nothing about a connection declared https against a plain-HTTP upstream")
	}
	// CD-042 asks for two things in the same breath: what is wrong, and what
	// to type. A warning without the command leaves the user with the raw
	// symptom the requirement exists to translate.
	if !strings.Contains(got, "protocol mismatch") {
		t.Errorf("the warning does not name the mismatch: %q", got)
	}
	if !strings.Contains(got, "config connection modify") {
		t.Errorf("the warning does not name the corrective command: %q", got)
	}
	if !strings.Contains(got, conn.Name) {
		t.Errorf("the warning does not say which connection: %q", got)
	}
}

func TestConnectSaysNothingWhenTheProtocolMatches(t *testing.T) {
	port := plainHTTPUpstream(t)
	conn := config.ConnectionEntry{
		Name:            "fine",
		ServicePort:     port,
		ServiceProtocol: "http", // matches what the port answers
	}

	var out bytes.Buffer
	warnProtocolMismatch(&out, conn)
	if out.Len() != 0 {
		t.Errorf("a correctly configured connection produced a warning: %q", out.String())
	}
}

func TestConnectSaysNothingWhenNothingIsListening(t *testing.T) {
	// Not a protocol question: the local service simply is not up yet, which
	// connect reports through its own failure path. Guessing "mismatch" here
	// would send the user to change a setting that is correct.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()

	var out bytes.Buffer
	warnProtocolMismatch(&out, config.ConnectionEntry{
		Name: "down", ServicePort: port, ServiceProtocol: "https",
	})
	if out.Len() != 0 {
		t.Errorf("a closed port produced a protocol warning: %q", out.String())
	}
}
