// Command loadtest opens N concurrent tunnels against a running
// qalum-server and holds them, so the cost of a held connection can be
// measured from outside the process.
//
// It is a QC harness, not a shipped binary and not a throughput benchmark. The
// question it answers is "how many idle-to-lightly-used tunnels does one
// process hold, and what is the marginal cost of each"; bytes per second
// through a tunnel is a separate measurement this tool does not make.
//
// Used by docs/qc/2026-08-26-capacity.md — see that report for the invocation,
// the numbers, and what they do and do not establish.
//
// The server under test needs LIM-001's per-principal cap lifted, or N is
// capped at limits.maxTunnelsPerIdentity regardless of what is asked for:
//
//	qalum-server -config <cfg> --limits.maxTunnelsPerIdentity=0 --tunnels.randomFallback=true
//	loadtest -server ws://127.0.0.1:18200/connect -n 5000 -ramp 1ms -hold 30s
//
// Keep -ramp non-zero. Dialling N sockets at once overruns the listener's
// accept backlog and measures the backlog rather than the server (see the
// report's B-1).
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/client"
)

func main() {
	var (
		serverURL = flag.String("server", "ws://127.0.0.1:18080/connect", "control channel URL")
		tokenFile = flag.String("tokens", "", "file with one API key per line")
		count     = flag.Int("n", 100, "tunnels to open")
		ramp      = flag.Duration("ramp", 5*time.Millisecond, "delay between dials")
		hold      = flag.Duration("hold", 20*time.Second, "how long to hold them open")
		upPort    = flag.Int("upstream-port", 0, "upstream port; 0 starts a local one")
	)
	flag.Parse()

	tokens, err := readTokens(*tokenFile)
	if err != nil {
		fmt.Fprintln(os.Stderr, "tokens:", err)
		os.Exit(1)
	}
	if len(tokens) == 0 {
		fmt.Fprintln(os.Stderr, "no tokens")
		os.Exit(1)
	}

	port := *upPort
	if port == 0 {
		port = startUpstream()
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var (
		established atomic.Int64
		failed      atomic.Int64
		wg          sync.WaitGroup
	)
	// Silence the client's own logging; it would dominate the output.
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))

	start := time.Now()
	firstErr := make(chan error, 1)
	for i := 0; i < *count; i++ {
		wg.Add(1)
		tok := tokens[i%len(tokens)]
		go func(i int, tok string) {
			defer wg.Done()
			err := client.DialAndRun(ctx, client.ConnectOptions{
				ServerURL:    *serverURL,
				Token:        tok,
				Upstream:     client.Upstream{Port: port, Protocol: "http"},
				AcceptRandom: true,
				Logger:       quiet,
				OnEstablished: func(client.Established) {
					established.Add(1)
				},
			})
			if err != nil && ctx.Err() == nil {
				failed.Add(1)
				select {
				case firstErr <- err:
				default:
				}
			}
		}(i, tok)
		time.Sleep(*ramp)
	}

	// Let the last dials settle.
	deadline := time.Now().Add(10 * time.Second)
	for established.Load()+failed.Load() < int64(*count) && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	rampDone := time.Since(start)

	fmt.Printf("established=%d failed=%d in %v\n", established.Load(), failed.Load(), rampDone.Round(time.Millisecond))
	select {
	case err := <-firstErr:
		fmt.Printf("first error: %v\n", err)
	default:
	}

	fmt.Printf("holding for %v ...\n", *hold)
	time.Sleep(*hold)
	fmt.Printf("still established=%d failed=%d\n", established.Load(), failed.Load())

	cancel()
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		fmt.Println("some tunnels did not shut down within 10s")
	}
}

// readTokens loads one token per line, ignoring blanks.
func readTokens(path string) ([]string, error) {
	if path == "" {
		if t := os.Getenv("QALUM_TOKEN"); t != "" {
			return []string{t}, nil
		}
		return nil, fmt.Errorf("need -tokens or QALUM_TOKEN")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, line := range splitLines(string(b)) {
		if line != "" {
			out = append(out, line)
		}
	}
	return out, nil
}

func splitLines(s string) []string {
	var out []string
	cur := ""
	for _, r := range s {
		switch r {
		case '\n', '\r':
			out = append(out, trimSpace(cur))
			cur = ""
		default:
			cur += string(r)
		}
	}
	out = append(out, trimSpace(cur))
	return out
}

func trimSpace(s string) string {
	for len(s) > 0 && (s[0] == ' ' || s[0] == '\t') {
		s = s[1:]
	}
	for len(s) > 0 && (s[len(s)-1] == ' ' || s[len(s)-1] == '\t') {
		s = s[:len(s)-1]
	}
	return s
}

// startUpstream runs a trivial HTTP server for the tunnels to forward to.
func startUpstream() int {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	go http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok"))
	}))
	return ln.Addr().(*net.TCPAddr).Port
}
