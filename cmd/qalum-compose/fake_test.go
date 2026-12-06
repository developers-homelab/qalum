package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// fakeDaemon is the daemon API in memory: an http.RoundTripper that answers
// as the daemon would, records every request, and opens no connection.
type fakeDaemon struct {
	t      *testing.T
	apiMax string
	apiMin string
	info   status
	// routes answer "METHOD /path" (the path after /v1.2); a route is called
	// once per request, with the request's body.
	routes map[string]func(r *http.Request, body []byte) *http.Response

	mu       sync.Mutex
	requests []recorded
}

type recorded struct {
	Method string
	Path   string // after the version prefix
	Query  string
	Body   string
	Host   string
	Origin string
}

func newFakeDaemon(t *testing.T) *fakeDaemon {
	return &fakeDaemon{t: t, apiMax: "1.2", apiMin: "1.0", routes: map[string]func(*http.Request, []byte) *http.Response{}}
}

func (f *fakeDaemon) RoundTrip(r *http.Request) (*http.Response, error) {
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
		_ = r.Body.Close()
	}
	path := r.URL.Path
	if path == "/_ping" {
		f.record(r, path, body)
		resp := respond(http.StatusOK, "text/plain", "OK")
		resp.Header.Set(headerAPIVersion, f.apiMax)
		resp.Header.Set(headerMinAPIVersion, f.apiMin)
		return resp, nil
	}
	if !strings.HasPrefix(path, "/v"+apiVersion+"/") {
		f.t.Errorf("request %s %s is not on API %s", r.Method, path, apiVersion)
		return jsonResponse(http.StatusBadRequest, apiError{Message: "bad version", Code: "api_version_unsupported", ExitCode: 1}), nil
	}
	path = strings.TrimPrefix(path, "/v"+apiVersion)
	f.record(r, path, body)
	if h, ok := f.routes[r.Method+" "+path]; ok {
		return h(r, body), nil
	}
	if r.Method == http.MethodGet && path == "/info" {
		return jsonResponse(http.StatusOK, f.info), nil
	}
	return jsonResponse(http.StatusNotFound, apiError{Message: "no route " + r.Method + " " + path, Code: "not_found", ExitCode: 1}), nil
}

func (f *fakeDaemon) record(r *http.Request, path string, body []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, recorded{
		Method: r.Method, Path: path, Query: r.URL.RawQuery, Body: string(body),
		Host: r.Host, Origin: r.Header.Get("Origin") + r.Header.Get("Referer"),
	})
}

// sent is the requests made to "METHOD /path", in order.
func (f *fakeDaemon) sent(route string) []recorded {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []recorded
	for _, r := range f.requests {
		if r.Method+" "+r.Path == route {
			out = append(out, r)
		}
	}
	return out
}

func (f *fakeDaemon) on(route string, h func(r *http.Request, body []byte) *http.Response) {
	f.routes[route] = h
}

// answer makes route answer with the responses in turn, the last one again
// after that.
func (f *fakeDaemon) answer(route string, responses ...func() *http.Response) {
	n := 0
	f.on(route, func(*http.Request, []byte) *http.Response {
		i := min(n, len(responses)-1)
		n++
		return responses[i]()
	})
}

func respond(code int, contentType, body string) *http.Response {
	return &http.Response{
		StatusCode: code,
		Status:     http.StatusText(code),
		Header:     http.Header{"Content-Type": {contentType}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func jsonResponse(code int, v any) *http.Response {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return respond(code, "application/json", string(b))
}

func ndjsonResponse(lines ...any) *http.Response {
	var b strings.Builder
	for _, l := range lines {
		j, err := json.Marshal(l)
		if err != nil {
			panic(err)
		}
		b.Write(j)
		b.WriteByte('\n')
	}
	return respond(http.StatusOK, "application/x-ndjson", b.String())
}

// streamResponse is an NDJSON answer the test writes to as it goes.
func streamResponse(r io.ReadCloser) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK, Status: "OK",
		Header: http.Header{"Content-Type": {"application/x-ndjson"}},
		Body:   r,
	}
}

func writeLine(t *testing.T, w io.Writer, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(append(b, '\n')); err != nil {
		t.Errorf("write stream line: %v", err)
	}
}

// testDir is an absolute directory on this platform, never read.
func testDir(parts ...string) string {
	root := "/work"
	if runtime.GOOS == "windows" {
		root = `C:\work`
	}
	return filepath.Join(append([]string{root}, parts...)...)
}

// harness runs the plugin against a fake daemon.
type harness struct {
	f      *fakeDaemon
	env    *environment
	stdout *bytes.Buffer
	stderr *bytes.Buffer
	vars   map[string]string
	wd     string
}

func newHarness(t *testing.T) *harness {
	h := &harness{f: newFakeDaemon(t), stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{}, vars: map[string]string{}, wd: testDir("shop", "web")}
	h.env = &environment{
		stdin:  strings.NewReader(""),
		stdout: h.stdout,
		stderr: h.stderr,
		getenv: func(k string) string { return h.vars[k] },
		getwd:  func() (string, error) { return h.wd, nil },
		connect: func() (*client, string, error) {
			return &client{hc: &http.Client{Transport: h.f}}, "test-endpoint", nil
		},
	}
	return h
}

func (h *harness) exec(args ...string) int {
	return execute(context.Background(), args, h.env)
}

func (h *harness) execCtx(ctx context.Context, args ...string) int {
	return execute(ctx, args, h.env)
}

// shop is the stack the tests use.
func shop() stackInfo {
	return stackInfo{
		Name: "shop", File: testDir("shop", "qalum-compose.yaml"), Dir: testDir("shop"), CurrentServer: "staging",
		Connections: []stackConnection{
			{Name: "api", TunnelName: "shop-api", State: "closed"},
			{Name: "web", TunnelName: "shop-web", State: "closed"},
		},
	}
}

func decodeBody(t *testing.T, body string, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(body), v); err != nil {
		t.Fatalf("request body %q: %v", body, err)
	}
}
