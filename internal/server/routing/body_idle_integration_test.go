//go:build integration

package routing

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/server/routing/wire"
)

func TestAStalledBodyIsAnsweredWith408(t *testing.T) {
	dp, m := idleTunnel(t) // the application never answers
	dp.RequestBodyIdleTO = 200 * time.Millisecond
	dp.RespHeaderTO = 10 * time.Second // so a 504 cannot be what ends it
	srv := httptest.NewServer(dp.ServeTunnel("demo"))
	defer srv.Close()

	c, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close()
	fmt.Fprintf(c, "POST /upload HTTP/1.1\r\nHost: demo.tunnel.example.com\r\nContent-Length: 1000\r\n\r\npartial")
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		t.Fatalf("no answer to a caller that stalled mid-body: %v", err)
	}
	if !strings.Contains(line, "408") {
		t.Fatalf("status line = %q, want 408", strings.TrimSpace(line))
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	var aborted bool
	for _, fr := range m.sent {
		if fr.T == wire.TypeErr {
			aborted = true
		}
	}
	if !aborted {
		t.Fatal("the application was not told the body broke off; its request is left waiting for the rest")
	}
}

func TestTheDrainBeforeA413IsBoundedToo(t *testing.T) {
	// A declared length over the limit is refused before anything is
	// forwarded, after reading up to 1 MiB so the caller can read the answer.
	// That read had no limit at all: a caller that stalled kept the handler
	// waiting for as long as it stayed connected.
	dp, _ := idleTunnel(t)
	dp.MaxRequestBody = 1000
	dp.RequestBodyIdleTO = 200 * time.Millisecond
	srv := httptest.NewServer(dp.ServeTunnel("demo"))
	defer srv.Close()

	c, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close()
	fmt.Fprintf(c, "POST /upload HTTP/1.1\r\nHost: demo.tunnel.example.com\r\nContent-Length: 5000\r\n\r\npartial")
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		t.Fatalf("no answer to a stalled caller whose body is over the limit: %v", err)
	}
	if !strings.Contains(line, "413") {
		t.Fatalf("status line = %q, want 413", strings.TrimSpace(line))
	}
}

func TestASlowButSteadyBodyIsNotCutOff(t *testing.T) {
	// The limit is on the silence between pieces, not on the whole upload:
	// 360ms of body arriving every 60ms is well inside a 150ms idle limit.
	dp, m := idleTunnel(t)
	m.respondOnEnd = replyOK(http.StatusCreated, map[string]string{}, "stored")
	dp.RequestBodyIdleTO = 150 * time.Millisecond
	srv := httptest.NewServer(dp.ServeTunnel("demo"))
	defer srv.Close()

	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/upload", &slowBody{chunks: 6, gap: 60 * time.Millisecond})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d for a slow but steady upload, want the application's 201", resp.StatusCode)
	}
}
