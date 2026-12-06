//go:build integration

package upstream

import (
	"net"
	"testing"
	"time"
)

// The probe answers one question for `connect`: is the service demonstrably
// not started? Only a refused connection says so. A name that does not
// resolve, or a host that does not answer, is something else, and calling it
// "nothing is listening" sent people looking for a service that was running.

func TestTheProbeTellsAListeningPortFromAClosedOne(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if got, err := ProbePort(addr, 2*time.Second); got != PortListening {
		t.Fatalf("listening %s = %v (%v), want listening", addr, got, err)
	}
	_ = ln.Close()
	// What the kernel says here differs by platform -- ECONNREFUSED, or
	// WSAECONNREFUSED on Windows -- and both are a closed port.
	if got, err := ProbePort(addr, 2*time.Second); got != PortClosed {
		t.Fatalf("closed %s = %v (%v), want closed", addr, got, err)
	}
}
