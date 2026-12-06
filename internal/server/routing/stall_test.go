//go:build integration

package routing

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// stall_test.go covers LIM-003's last sentence: on sustained backpressure the
// server fails the individual stream. With flow control a caller that stops
// reading no longer overflows a queue; it holds its stream up, and without a
// bound it would hold it for good.

type endless struct{}

func (endless) Read(p []byte) (int, error) { return len(p), nil }

func TestACallerThatStopsReadingFailsItsResponseAfterTheIdleTimeout(t *testing.T) {
	result := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, err := copyFlushing(w, endless{}, 0, 300*time.Millisecond)
		result <- err
		panic(http.ErrAbortHandler)
	}))
	t.Cleanup(srv.Close)

	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	fmt.Fprintf(conn, "GET / HTTP/1.1\r\nHost: demo.tunnel.example.com\r\n\r\n")
	// ...and never read a byte of the answer.

	select {
	case err := <-result:
		if !errors.Is(err, errCallerStalled) {
			t.Fatalf("copy ended with %v, want errCallerStalled", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("a caller that stopped reading held its response up for good")
	}
}

func TestACallerThatKeepsReadingIsNotCutOffByTheIdleTimeout(t *testing.T) {
	// The bound is on a write making no progress, not on the response's
	// length: a long response read steadily finishes.
	const size = 64 << 20
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if _, err := copyFlushing(w, &limited{n: size}, 0, 50*time.Millisecond); err != nil {
			panic(http.ErrAbortHandler)
		}
	}))
	t.Cleanup(srv.Close)
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := make([]byte, 1<<20)
	var total int
	for {
		n, err := resp.Body.Read(buf)
		total += n
		if err != nil {
			break
		}
	}
	if total != size {
		t.Fatalf("read %d of %d bytes", total, size)
	}
}

type limited struct{ n int }

func (l *limited) Read(p []byte) (int, error) {
	if l.n == 0 {
		return 0, io.EOF
	}
	if len(p) > l.n {
		p = p[:l.n]
	}
	l.n -= len(p)
	return len(p), nil
}
