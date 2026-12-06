//go:build integration

package commands

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/config"
)

func TestConnectRefusesAnUpstreamWithNothingListening(t *testing.T) {
	// CD-041 says the probe needs no server contact and CD-036 reserves exit 6
	// for the result. Neither happened: `connect` printed the established
	// block -- "connected", a public URL, and a warning that the upstream was
	// now publicly reachable -- and exited 0, for a port with nothing behind
	// it. Every request through that tunnel then answered 502.
	//
	// The command itself calls os.Exit, so what is exercised here is the check
	// it now makes first; the exit code is verified against the real binary.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().(*net.TCPAddr)

	if err := checkUpstreamListening(config.ConnectionEntry{ServicePort: addr.Port}); err != nil {
		t.Errorf("a listening port was reported as dead: %v", err)
	}

	_ = ln.Close()
	if err := checkUpstreamListening(config.ConnectionEntry{ServicePort: addr.Port}); err == nil {
		t.Error("a closed port was reported as fine; connect would publish a URL that answers 502")
	}
}

func TestDoctorSaysWhyAnUpstreamCannotBeReached(t *testing.T) {
	// doctor is a pre-flight: an upstream it cannot reach fails the check
	// (CD-043), but "nothing is listening" is only the reason when the port
	// refused the connection.
	t.Setenv("QALUM_LANG", "en")
	r := doctorPortCheck("connection:x", config.ConnectionEntry{ServiceHost: "nosuch.invalid", ServicePort: 80})
	if r.Status != "fail" || !strings.Contains(r.Message, "could not resolve nosuch.invalid") ||
		strings.Contains(r.Message, "nothing is listening") {
		t.Errorf("unresolvable host = %+v, want a failure saying it does not resolve", r)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	r = doctorPortCheck("connection:x", config.ConnectionEntry{ServicePort: port})
	if r.Status != "fail" || !strings.Contains(r.Message, "nothing is listening") {
		t.Errorf("closed port = %+v, want nothing is listening", r)
	}
}

func TestDoctorDoesNotConfirmHTTPForSomethingThatIsNot(t *testing.T) {
	// CD-042 asks the check to name a protocol mismatch. It only ever compared
	// TLS against not-TLS, so anything that accepted a TCP connection and was
	// not TLS came back as "http confirmed" -- including a service speaking no
	// HTTP at all, whose every request through the tunnel answered 502.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			// Read before answering. A server that writes and hangs up without
			// reading provokes a reset that can discard its own bytes, which
			// would be testing the harness rather than the probe.
			go func(c net.Conn) {
				defer c.Close()
				_ = c.SetReadDeadline(time.Now().Add(time.Second))
				buf := make([]byte, 1024)
				_, _ = c.Read(buf)
				_, _ = c.Write([]byte("\x00\x01\x02\x03 not http at all\n"))
			}(c)
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port

	r, ok := doctorProtocolCheck("connection:raw", config.ConnectionEntry{
		Name: "raw", ServicePort: port,
	})
	if !ok {
		t.Fatal("the protocol check declined to answer for a listening port")
	}
	if r.Status == "ok" {
		t.Fatalf("reported %q for a port that speaks no HTTP", r.Message)
	}
	if !strings.Contains(r.Message, "not with HTTP") {
		t.Errorf("message does not name the mismatch: %q", r.Message)
	}
}

func TestDoctorStillConfirmsARealHTTPUpstream(t *testing.T) {
	// The stricter probe must not turn a working upstream into a warning.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	port := 0
	if _, p, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://")); err == nil {
		port, _ = strconv.Atoi(p)
	}

	r, ok := doctorProtocolCheck("connection:web", config.ConnectionEntry{
		Name: "web", ServicePort: port,
	})
	if !ok || r.Status != "ok" {
		t.Fatalf("a real HTTP upstream reported %+v", r)
	}
}

func TestDoctorFailsWhenTheUpstreamCertificateIsNotTrusted(t *testing.T) {
	// --service-tls-verify asks for a certificate this machine can trust. The
	// probe took the flag and ignored it -- the parameter was `_ bool` -- so a
	// self-signed upstream reported "https confirmed", connect printed
	// "connected", and every request through the tunnel answered 502 with
	// nothing anywhere saying why.
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	port := 0
	if _, p, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "https://")); err == nil {
		port, _ = strconv.Atoi(p)
	}

	// Without the flag, a self-signed upstream is fine: that is the default.
	if r, ok := doctorProtocolCheck("connection:tls", config.ConnectionEntry{
		Name: "tls", ServicePort: port, ServiceProtocol: "https",
	}); !ok || r.Status != "ok" {
		t.Fatalf("without --service-tls-verify: %+v", r)
	}

	// With it, the same upstream must not be reported as confirmed.
	r, ok := doctorProtocolCheck("connection:tlsv", config.ConnectionEntry{
		Name: "tlsv", ServicePort: port, ServiceProtocol: "https", ServiceTLSVerify: true,
	})
	if !ok {
		t.Fatal("the protocol check declined to answer")
	}
	if r.Status == "ok" {
		t.Fatalf("reported %q for a certificate the machine does not trust", r.Message)
	}
	if !strings.Contains(r.Message, "certificate is not accepted") {
		t.Errorf("message does not name the cause: %q", r.Message)
	}
}
