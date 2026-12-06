//go:build integration

package commands

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/client"
	"github.com/developers-homelab/qalum/internal/cli/daemon"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/inspect"
)

// stubRecording is a tunnel the server accepted, through which the requests
// in record pass once it is up.
func stubRecording(record func(s *inspect.Store)) func(context.Context, client.ConnectOptions) error {
	return func(ctx context.Context, opts client.ConnectOptions) error {
		if opts.OnEstablished != nil {
			opts.OnEstablished(client.Established{Requested: opts.RequestedPrefix, Allocated: opts.RequestedPrefix,
				PublicHost: opts.RequestedPrefix + ".example.com"})
		}
		record(opts.Inspect)
		<-ctx.Done()
		return ctx.Err()
	}
}

func openInspecting(t *testing.T, sock, name string, port int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := daemon.Connect(ctx, sock)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer c.Close()
	if _, _, err := c.OpenTunnel(ctx, daemon.TunnelSpec{
		Name: name, Server: "test", App: name,
		Credential: &daemon.CredentialSpec{Kind: daemon.CredentialToken,
			Token: "pth_test", ServerHost: "http://127.0.0.1:1"},
		ServicePort: port, Detach: true, Inspect: &daemon.InspectSpec{Enabled: true},
	}); err != nil {
		t.Fatalf("open %s: %v", name, err)
	}
}

func gz(s string) []byte {
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	_, _ = w.Write([]byte(s))
	_ = w.Close()
	return b.Bytes()
}

// threeRequests is a webhook that failed, one that worked, and a health check.
func threeRequests(s *inspect.Store) {
	c := s.Begin(inspect.Request{Method: "POST", Path: "/webhooks/stripe",
		Header: map[string][]string{"Content-Type": {"application/json"}, "Authorization": {"Bearer sk_test_1"}}})
	c.SetRequestBody([]byte(`{"type":"invoice.paid","id":"evt_1"}`))
	c.Response(500, map[string][]string{"Content-Type": {"text/plain"}}, nil)
	c.ResponseData([]byte("TypeError: customer"))
	c.Finish(inspect.OutcomeOK, "")

	c = s.Begin(inspect.Request{Method: "POST", Path: "/webhooks/stripe"})
	c.Response(200, map[string][]string{"Content-Type": {"application/json"}, "Content-Encoding": {"gzip"}}, nil)
	c.ResponseData(gz(`{"received":true}`))
	c.Finish(inspect.OutcomeOK, "")

	c = s.Begin(inspect.Request{Method: "GET", Path: "/health"})
	c.Response(200, nil, nil)
	c.Finish(inspect.OutcomeOK, "")
}

func TestInspectListsNewestFirstAndFiltersByStatus(t *testing.T) {
	isolatedHome(t)
	sock := withRunningDaemon(t, stubRecording(threeRequests))
	openInspecting(t, sock, "shop", 3000)

	out, err := runCmd(t, "inspect", "shop")
	if err != nil {
		t.Fatalf("inspect: %v\n%s", err, out)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	var rows []string
	for _, l := range lines {
		if strings.HasPrefix(l, "1 ") || strings.HasPrefix(l, "2 ") || strings.HasPrefix(l, "3 ") {
			rows = append(rows, l)
		}
	}
	if len(rows) != 3 || !strings.HasPrefix(rows[0], "3 ") || !strings.Contains(rows[2], "500") {
		t.Fatalf("rows newest first with statuses, got:\n%s", out)
	}
	if !strings.Contains(lines[0], "shop") || !strings.Contains(lines[0], "recorded 3") || !strings.Contains(lines[0], "recording") {
		t.Fatalf("banner = %q", lines[0])
	}
	out, _ = runCmd(t, "inspect", "shop", "--status", "5xx")
	if !strings.Contains(out, "500") || strings.Contains(out, "/health") {
		t.Fatalf("--status 5xx:\n%s", out)
	}
	if _, err := runCmd(t, "inspect", "shop", "--status", "abc"); codeOf(err) != exitcode.UsageConfigError {
		t.Fatalf("a bad status filter = %v", err)
	}
}

func TestInspectShowsOneRequestDecodedAndInFull(t *testing.T) {
	isolatedHome(t)
	sock := withRunningDaemon(t, stubRecording(threeRequests))
	openInspecting(t, sock, "shop", 3000)

	out, err := runCmd(t, "inspect", "shop", "1")
	if err != nil {
		t.Fatalf("inspect 1: %v", err)
	}
	for _, want := range []string{"#1  POST /webhooks/stripe", "500 Internal Server Error",
		"Authorization  Bearer sk_test_1", `"type": "invoice.paid"`, "TypeError: customer", "qalum replay shop 1"} {
		if !strings.Contains(out, want) {
			t.Errorf("detail lacks %q:\n%s", want, out)
		}
	}
	out, _ = runCmd(t, "inspect", "shop", "2")
	if !strings.Contains(out, `"received": true`) || !strings.Contains(out, "decompressed from gzip") {
		t.Fatalf("gzip response not shown decoded:\n%s", out)
	}
	// --body gives the bytes, for a file.
	out, _ = runCmd(t, "inspect", "shop", "1", "--body", "req")
	if out != `{"type":"invoice.paid","id":"evt_1"}` {
		t.Fatalf("--body req = %q", out)
	}
	if _, err := runCmd(t, "inspect", "shop", "99"); codeOf(err) != exitcode.UsageConfigError || !strings.Contains(err.Error(), "#99") {
		t.Fatalf("unknown id = %v", err)
	}
}

func TestInspectJSONIsOneDocumentWithBodies(t *testing.T) {
	isolatedHome(t)
	sock := withRunningDaemon(t, stubRecording(threeRequests))
	openInspecting(t, sock, "shop", 3000)
	out := captureCmdOut(t, func() error { _, err := runCmd(t, "inspect", "shop", "--json"); return err })
	var got []inspect.Exchange
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("not one JSON document (CD-033): %v\n%s", err, out)
	}
	if len(got) != 3 || string(got[0].RequestBody.Data) != `{"type":"invoice.paid","id":"evt_1"}` {
		t.Fatalf("export = %+v", got)
	}
}

func TestReplayOfAPostNeedsYesWhenNobodyCanBeAsked(t *testing.T) {
	isolatedHome(t)
	hits := make(chan *http.Request, 4)
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		hits <- r
		_, _ = io.WriteString(w, "ok now")
	}))
	defer app.Close()
	sock := withRunningDaemon(t, stubRecording(threeRequests))
	openInspecting(t, sock, "shop", app.Listener.Addr().(*net.TCPAddr).Port)

	_, err := runCmd(t, "replay", "shop", "1")
	if codeOf(err) != exitcode.UsageConfigError || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("replay of a POST, non-interactive, no --yes = %v", err)
	}
	select {
	case <-hits:
		t.Fatal("the application was sent a request nobody confirmed")
	default:
	}

	out, err := runCmd(t, "replay", "shop", "1", "--yes", "-H", "X-Debug: 1")
	if err != nil {
		t.Fatalf("replay --yes: %v\n%s", err, out)
	}
	r := <-hits
	if r.Header.Get("X-Debug") != "1" || r.Header.Get("Authorization") != "Bearer sk_test_1" {
		t.Fatalf("application saw %v", r.Header)
	}
	for _, want := range []string{"#4 ↻1", "original #1", "replay #4", "500", "200", "ok now"} {
		if !strings.Contains(out, want) {
			t.Errorf("replay output lacks %q:\n%s", want, out)
		}
	}
	list, _ := runCmd(t, "inspect", "shop")
	if !strings.Contains(list, "↻1 /webhooks/stripe") {
		t.Fatalf("the replay is not listed beside its original:\n%s", list)
	}
}
