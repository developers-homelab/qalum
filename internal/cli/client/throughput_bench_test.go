//go:build integration

package client

import (
	"bytes"
	"crypto/rand"
	"io"
	"net/http"
	"testing"
)

// The throughput benchmarks drive bytes through a real client and server wire
// loop in one process: a body through the tunnel and back, nothing else. They
// exist for the frame-format decision (plan §3.9 P2, docs/qc/2026-11-22-throughput.md)
// and to catch a regression in bytes per CPU second:
//
//	go test ./internal/cli/client/ -run '^$' -bench Tunnel -benchtime 20x -cpuprofile cpu.out

const benchBody = 4 << 20

func randomBody(b *testing.B) []byte {
	b.Helper()
	buf := make([]byte, benchBody)
	if _, err := rand.Read(buf); err != nil {
		b.Fatal(err)
	}
	return buf
}

func BenchmarkTunnelDownload(b *testing.B) {
	body := randomBody(b)
	base := tunnelTestbed(b, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(body)
	}))
	b.SetBytes(benchBody)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req, _ := http.NewRequest(http.MethodGet, base+"/blob", nil)
		req.Host = "demo.tunnel.example.com"
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			b.Fatal(err)
		}
		n, _ := io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if n != benchBody {
			b.Fatalf("got %d bytes, want %d", n, benchBody)
		}
	}
}

func BenchmarkTunnelUpload(b *testing.B) {
	body := randomBody(b)
	base := tunnelTestbed(b, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, _ := io.Copy(io.Discard, r.Body)
		if n != benchBody {
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	b.SetBytes(benchBody)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req, _ := http.NewRequest(http.MethodPost, base+"/sink", bytes.NewReader(body))
		req.Host = "demo.tunnel.example.com"
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			b.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			b.Fatalf("status %d", resp.StatusCode)
		}
	}
}
