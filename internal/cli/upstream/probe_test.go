package upstream

import (
	"errors"
	"net"
	"syscall"
	"testing"
	"time"
)

func TestAnUnresolvableHostIsNotAClosedPort(t *testing.T) {
	// .invalid never resolves (RFC 6761).
	if got, err := ProbePort("nosuch.invalid:80", 2*time.Second); got != PortUnresolved {
		t.Fatalf("nosuch.invalid:80 = %v (%v), want unresolved", got, err)
	}
	dns := &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: "svc.lan", IsNotFound: true}}
	if got := classifyDial(dns); got != PortUnresolved {
		t.Fatalf("%v = %v, want unresolved", dns, got)
	}
}

type timeoutError struct{}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

func TestAHostThatDoesNotAnswerIsNotAClosedPort(t *testing.T) {
	for _, err := range []error{
		&net.OpError{Op: "dial", Net: "tcp", Err: timeoutError{}},
		&net.OpError{Op: "dial", Net: "tcp", Err: syscall.EHOSTUNREACH},
		&net.OpError{Op: "dial", Net: "tcp", Err: syscall.ENETUNREACH},
		errors.New("something this probe has never seen"),
	} {
		if got := classifyDial(err); got != PortNoAnswer {
			t.Errorf("%v = %v, want no answer", err, got)
		}
	}
}
