//go:build integration

package failure

import (
	"fmt"
	"net"
	"testing"
	"time"
)

func TestAResetFromThisPlatformsKernelIsATransportDrop(t *testing.T) {
	// The test above builds syscall.ECONNRESET by hand, which no Windows
	// socket returns: Windows says WSAECONNRESET (10054), and
	// errors.Is(WSAECONNRESET, syscall.ECONNRESET) is false. A server that
	// reset the connection during a first attempt was then "unknown" there --
	// exit 1 and no retry -- while Linux retried. This one is the real error.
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
	_ = server.(*net.TCPConn).SetLinger(0) // close with RST
	_ = server.Close()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, readErr := c.Read(make([]byte, 1))
	if readErr == nil {
		t.Fatal("a read from a reset connection succeeded")
	}
	err = fmt.Errorf("failed to read frame header: %w", readErr)
	if got := Reason(err); got != CodeUnreachable {
		t.Errorf("Reason(%v) = %q, want %q", err, got, CodeUnreachable)
	}
	if !Retryable(err) {
		t.Errorf("Retryable(%v) = false; CLI-002 requires reconnecting from a dropped path", err)
	}
}
