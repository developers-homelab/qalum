//go:build integration

package sockerr

import (
	"net"
	"testing"
	"time"
)

// These tests use what this machine's kernel actually returns. A test that
// builds syscall.ECONNRESET by hand passes on Windows too, where no socket
// ever returns it: Windows says WSAECONNRESET (10054), and
// errors.Is(WSAECONNRESET, syscall.ECONNRESET) is false.

// closedPortError dials a port nothing listens on.
func closedPortError(t *testing.T) error {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	c, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err == nil {
		_ = c.Close()
		t.Fatalf("%s accepted a connection after its listener closed", addr)
	}
	return err
}

// resetError reads from a connection the other end reset (SO_LINGER 0).
func resetError(t *testing.T) error {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			close(accepted)
			return
		}
		accepted <- c
	}()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	server, ok := <-accepted
	if !ok {
		t.Fatal("accept failed")
	}
	_ = server.(*net.TCPConn).SetLinger(0)
	_ = server.Close()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, err = c.Read(make([]byte, 1))
	if err == nil {
		t.Fatal("a read from a reset connection succeeded")
	}
	return err
}

func TestARefusedConnectionIsRefusedOnThisPlatform(t *testing.T) {
	err := closedPortError(t)
	if !Refused(err) {
		t.Fatalf("Refused(%v) = false", err)
	}
	if Dropped(err) {
		t.Fatalf("Dropped(%v) = true: a refusal is not a connection that went away", err)
	}
}

func TestAResetConnectionIsDroppedOnThisPlatform(t *testing.T) {
	err := resetError(t)
	if !Dropped(err) {
		t.Fatalf("Dropped(%v) = false", err)
	}
	if Refused(err) {
		t.Fatalf("Refused(%v) = true", err)
	}
}
