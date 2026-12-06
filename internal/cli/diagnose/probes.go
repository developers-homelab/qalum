package diagnose

import (
	"crypto/tls"
	"io"
	"net"
	"strconv"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/upstream"
)

// probes.go is how doctor looks at a connection's upstream without opening a
// tunnel (CD-041): a TCP connect, a TLS handshake, the smallest HTTP request.

// PortCheck reports whether anything is listening on the configured
// local port. CD-041 keeps this to a probe: no tunnel is established, and the
// server is never contacted.
//
// Every way of not reaching the upstream fails the check (CD-043: it is a
// pre-flight), but each says its own reason: "nothing is listening" only when
// the port refused the connection.
func PortCheck(tr Translate, checkName string, conn config.ConnectionEntry) Result {
	addr := UpstreamAddr(conn)
	state, err := upstream.ProbePort(addr, 750*time.Millisecond)
	switch state {
	case upstream.PortListening:
		return Result{checkName, "ok", tr("doctor.port.listening", "Addr", addr)}
	case upstream.PortClosed:
		return Result{checkName, "fail", tr("doctor.port.none", "Addr", addr)}
	case upstream.PortUnresolved:
		host, _, _ := net.SplitHostPort(addr)
		return Result{checkName, "fail", tr("doctor.port.unresolved", "Host", host)}
	}
	return Result{checkName, "fail", tr("doctor.port.noAnswer", "Addr", addr, "Err", err.Error())}
}

// ProtocolCheck implements CD-042: probe the configured local port and
// say so when it speaks the other protocol. The raw symptom -- a TLS handshake
// failure, or an HTTP parser meeting binary data -- is not something most
// users can act on, so the check names the mismatch and the fix.
func ProtocolCheck(tr Translate, checkName string, conn config.ConnectionEntry) (Result, bool) {
	if conn.ServicePort == 0 {
		return Result{}, false
	}
	addr := UpstreamAddr(conn)
	want := conn.ServiceProtocol
	if want == "" {
		want = "http"
	}

	c, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		return Result{}, false // nothing listening; not a protocol question
	}
	_ = c.Close()

	speaksTLS := PortSpeaksTLS(addr, conn.ServiceTLSVerify)
	switch {
	case want == "https" && !speaksTLS:
		return Result{checkName + ":protocol", "fail", tr("doctor.protocol.httpsPlain", "Addr", addr,
			"Fix", "qalum config connection modify "+conn.Name+" --service-protocol http")}, true
	case want == "http" && speaksTLS:
		// CD-042 names the mismatch and the fix. The description is localized
		// (the catalogue has carried this sentence in three languages while
		// nothing emitted it); the corrective command is not, because it is
		// something the user types.
		desc := tr("doctor.protocolMismatch.http", "Port", conn.ServicePort, "Name", conn.Name)
		return Result{checkName + ":protocol", "fail", tr("doctor.protocol.mismatchFix", "Desc", desc,
			"Fix", "qalum config connection modify "+conn.Name+" --service-protocol https")}, true
	}
	// A port that is not TLS is not thereby HTTP. This check used to stop
	// here and report "http confirmed" for anything that answered a TCP
	// connect -- including a service that speaks no HTTP at all, whose every
	// request through the tunnel returns 502. CD-042 asks the check to name a
	// mismatch; asserting the opposite is worse than saying nothing.
	if want == "https" && conn.ServiceTLSVerify {
		if ok, reason := tlsCertificateAccepted(addr, conn.ServiceSNI); !ok {
			return Result{checkName + ":protocol", "fail",
				tr("doctor.protocol.certRejected", "Addr", addr, "Reason", reason)}, true
		}
	}
	if want == "http" {
		switch speaksHTTP(addr) {
		case answersNotHTTP:
			return Result{checkName + ":protocol", "fail",
				tr("doctor.protocol.notHTTP", "Addr", addr, "Port", conn.ServicePort)}, true
		case answersUnknown:
			// It accepted the connection and said nothing in time. Some
			// servers wait for a complete request, and calling that a
			// mismatch would be a false alarm on a working upstream.
			return Result{checkName + ":protocol", "warn",
				tr("doctor.protocol.noAnswer", "Addr", addr)}, true
		}
	}
	return Result{checkName + ":protocol", "ok", tr("doctor.protocol.confirmed", "Want", want)}, true
}

// httpProbeResult is what a probe could establish about a port.
type httpProbeResult int

const (
	answersHTTP httpProbeResult = iota
	answersNotHTTP
	answersUnknown
)

// speaksHTTP sends the smallest well-formed request and looks at what comes
// back. An HTTP server of any version starts its response `HTTP/`; anything
// else answering on the port is not one, whatever else it may be.
//
// CD-041 keeps this local: it dials the configured port and contacts no server.
func speaksHTTP(addr string) httpProbeResult {
	c, err := net.DialTimeout("tcp", addr, 750*time.Millisecond)
	if err != nil {
		return answersUnknown
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(1500 * time.Millisecond))
	// A failed write is not the end of the probe. A service that greets the
	// caller and hangs up -- which is what a non-HTTP service on a web port
	// usually looks like -- has already closed by the time this lands, and
	// giving up here would report the very case the check exists to catch as
	// "could not tell".
	_, _ = c.Write([]byte("HEAD / HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: close\r\n\r\n"))
	buf := make([]byte, 5)
	n, err := io.ReadFull(c, buf)
	if err != nil && n == 0 {
		return answersUnknown
	}
	if n >= 5 && string(buf[:5]) == "HTTP/" {
		return answersHTTP
	}
	return answersNotHTTP
}

// PortSpeaksTLS reports whether a TLS handshake completes against addr. The
// certificate is not validated here: the question is which protocol the port
// speaks, not whether the certificate is one we would accept.
func PortSpeaksTLS(addr string, _ bool) bool {
	d := &net.Dialer{Timeout: 2 * time.Second}
	// InsecureSkipVerify on purpose: the question here is whether the port
	// speaks TLS at all, which a certificate this machine does not trust
	// answers just as well. Whether the certificate is acceptable is a
	// different question, asked by tlsCertificateAccepted when the connection
	// has --service-tls-verify set.
	c, err := tls.DialWithDialer(d, "tcp", addr, &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// tlsCertificateAccepted reports whether a verifying handshake succeeds, and
// why not when it does not.
//
// Nothing asked this before. `--service-tls-verify` was passed to a probe that
// ignored it -- the parameter was literally `_ bool` -- so a connection
// configured to require a certificate it can trust reported "https confirmed"
// against a self-signed one, `connect` printed "connected", and every request
// through the tunnel answered 502 with nothing anywhere saying why.
func tlsCertificateAccepted(addr, sni string) (ok bool, reason string) {
	host := sni
	if host == "" {
		h, _, err := net.SplitHostPort(addr)
		if err != nil {
			return false, err.Error()
		}
		host = h
	}
	d := &net.Dialer{Timeout: 2 * time.Second}
	c, err := tls.DialWithDialer(d, "tcp", addr, &tls.Config{ServerName: host})
	if err != nil {
		return false, err.Error()
	}
	_ = c.Close()
	return true, ""
}

// UpstreamAddr is where a connection's upstream actually is.
//
// The checks used to hardcode 127.0.0.1, so a connection pointed at another
// machine with --service-host was probed at the wrong address entirely: the
// port on this machine was reported as the state of a service somewhere else.
func UpstreamAddr(conn config.ConnectionEntry) string {
	host := conn.ServiceHost
	if host == "" {
		host = upstream.DefaultHost
	}
	return net.JoinHostPort(host, strconv.Itoa(conn.ServicePort))
}
