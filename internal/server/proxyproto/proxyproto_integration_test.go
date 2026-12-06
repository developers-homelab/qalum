//go:build integration

package proxyproto

import (
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestAListenerServesTheAddressTheHeaderNamed(t *testing.T) {
	// End to end through net/http, because the point of all of this is what a
	// handler sees in r.RemoteAddr.
	base, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	ln := NewListener(base)

	seen := make(chan string, 1)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.RemoteAddr
		w.WriteHeader(http.StatusNoContent)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	conn, err := net.Dial("tcp", base.Addr().String())
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.Write([]byte(
		"PROXY TCP4 203.0.113.7 198.51.100.1 56324 443\r\n" +
			"GET / HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}

	select {
	case addr := <-seen:
		if !strings.HasPrefix(addr, "203.0.113.7:") {
			t.Fatalf("the handler saw %q, want the address the header named", addr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the request never reached the handler")
	}
}

func TestAListenerDropsAConnectionWithNoHeaderAndKeepsServing(t *testing.T) {
	// One bad connection must not take the listener down: a scanner hitting
	// the port would otherwise stop the server.
	base, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	ln := NewListener(base)

	seen := make(chan string, 1)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.RemoteAddr
		w.WriteHeader(http.StatusNoContent)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	// A connection with no header. It is dropped.
	bad, err := net.Dial("tcp", base.Addr().String())
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	_, _ = bad.Write([]byte("GET / HTTP/1.1\r\nHost: x\r\n\r\n"))
	_ = bad.Close()

	// And the next good one is served.
	good, err := net.Dial("tcp", base.Addr().String())
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer func() { _ = good.Close() }()
	if _, err := good.Write([]byte(
		"PROXY TCP4 203.0.113.9 198.51.100.1 56324 443\r\n" +
			"GET / HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	select {
	case addr := <-seen:
		if !strings.HasPrefix(addr, "203.0.113.9:") {
			t.Fatalf("the handler saw %q", addr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a headerless connection took the listener down")
	}
}

func TestAHeaderAddressIsDistinguishableFromTheSocketPeer(t *testing.T) {
	// The trust decision turns on this. Without it the question asked was "is
	// this client a trusted proxy?", which is false for every address a
	// balancer reports -- while `PROXY UNKNOWN`, the one case that falls back
	// to the socket peer, answered true. Exactly inverted.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	pl := NewListener(ln)

	for _, tc := range []struct {
		name       string
		preamble   string
		wantHeader bool
		wantAddr   string
	}{
		{"a v1 header", "PROXY TCP4 203.0.113.77 10.0.0.1 51234 443\r\n", true, "203.0.113.77"},
		{"PROXY UNKNOWN", "PROXY UNKNOWN\r\n", false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			done := make(chan *Conn, 1)
			go func() {
				c, err := pl.Accept()
				if err != nil {
					done <- nil
					return
				}
				pc, _ := c.(*Conn)
				done <- pc
			}()
			client, err := net.Dial("tcp", ln.Addr().String())
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			defer client.Close()
			if _, err := client.Write([]byte(tc.preamble)); err != nil {
				t.Fatalf("write: %v", err)
			}
			pc := <-done
			if pc == nil {
				t.Fatal("no connection accepted")
			}
			defer pc.Close()

			if got := pc.FromHeader(); got != tc.wantHeader {
				t.Errorf("FromHeader() = %v, want %v", got, tc.wantHeader)
			}
			if tc.wantAddr != "" {
				host, _, _ := net.SplitHostPort(pc.RemoteAddr().String())
				if host != tc.wantAddr {
					t.Errorf("RemoteAddr = %s, want %s", host, tc.wantAddr)
				}
			}
		})
	}
}
