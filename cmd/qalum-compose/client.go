package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// The daemon API client: HTTP over the daemon's IPC endpoint, as the API
// document's Transport, Host and origin, Versions and Errors sections say.

const (
	apiHost = "qalum-daemon"
	// apiVersion is the one version this plugin speaks: 1.2 is the first with
	// /stacks, and the plugin has nothing to do without it.
	apiVersion = "1.2"

	headerAPIVersion    = "API-Version"
	headerMinAPIVersion = "Min-API-Version"
)

// client talks to one daemon.
type client struct {
	hc *http.Client
}

// newIPCClient is a client of the daemon at endpoint. Proxy stays unset: an
// HTTP_PROXY must never redirect a request meant for a local pipe.
func newIPCClient(endpoint string) *client {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			c, err := dialIPC(ctx, endpoint)
			if err != nil && isNotRunning(err) {
				return nil, errNoDaemon
			}
			return c, err
		},
		DisableCompression: true,
		MaxIdleConns:       2,
	}
	return &client{hc: &http.Client{Transport: tr}}
}

// versionError is a daemon whose API range does not hold apiVersion.
type versionError struct {
	Min, Max string
	TooOld   bool // the daemon is older than this plugin
}

func (e *versionError) Error() string {
	return fmt.Sprintf("the daemon speaks API %s to %s; qalum-compose needs %s", e.Min, e.Max, apiVersion)
}

// transportError is anything else that kept a request from an answer.
type transportError struct{ err error }

func (e *transportError) Error() string { return e.err.Error() }
func (e *transportError) Unwrap() error { return e.err }

// ping checks the daemon answers and speaks apiVersion (`GET /_ping`).
func (c *client) ping(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+apiHost+"/_ping", nil)
	if err != nil {
		return err
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return classify(err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<10))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &transportError{fmt.Errorf("ping answered %s", resp.Status)}
	}
	max, okMax := parseVersion(resp.Header.Get(headerAPIVersion))
	min, okMin := parseVersion(resp.Header.Get(headerMinAPIVersion))
	if !okMax || !okMin {
		return &transportError{errors.New("the daemon did not say which API versions it speaks")}
	}
	want, _ := parseVersion(apiVersion)
	if less(max, want) {
		return &versionError{Min: resp.Header.Get(headerMinAPIVersion), Max: resp.Header.Get(headerAPIVersion), TooOld: true}
	}
	if less(want, min) {
		return &versionError{Min: resp.Header.Get(headerMinAPIVersion), Max: resp.Header.Get(headerAPIVersion)}
	}
	return nil
}

// parseVersion reads "major.minor".
func parseVersion(s string) ([2]int, bool) {
	a, b, ok := strings.Cut(s, ".")
	if !ok {
		return [2]int{}, false
	}
	x, err1 := strconv.Atoi(a)
	y, err2 := strconv.Atoi(b)
	if err1 != nil || err2 != nil || x < 0 || y < 0 {
		return [2]int{}, false
	}
	return [2]int{x, y}, true
}

func less(a, b [2]int) bool {
	if a[0] != b[0] {
		return a[0] < b[0]
	}
	return a[1] < b[1]
}

// classify turns a failed exchange into errNoDaemon, the context's error, or a
// transportError.
func classify(err error) error {
	switch {
	case errors.Is(err, errNoDaemon):
		return errNoDaemon
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return context.Canceled
	}
	return &transportError{err}
}

// send makes one request on the agreed version. An answer of 400 or above is
// returned as an *apiError, its body read and closed; any other answer is the
// caller's to read and close.
func (c *client) send(ctx context.Context, method, path string, q url.Values, body any) (*http.Response, error) {
	u := "http://" + apiHost + "/v" + apiVersion + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, classify(err)
	}
	if resp.StatusCode >= 400 {
		defer resp.Body.Close()
		e := &apiError{Status: resp.StatusCode}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if json.Unmarshal(raw, e) != nil || e.Message == "" {
			e.Message = strings.TrimSpace(string(raw))
			if e.Message == "" {
				e.Message = resp.Status
			}
		}
		if e.ExitCode == 0 {
			e.ExitCode = 1
		}
		return nil, e
	}
	return resp, nil
}

// call makes a request and decodes a JSON answer into out (when out is not nil).
func (c *client) call(ctx context.Context, method, path string, q url.Values, body, out any) error {
	resp, err := c.send(ctx, method, path, q, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		if ctx.Err() != nil {
			return context.Canceled
		}
		return &transportError{fmt.Errorf("%s %s: %w", method, path, err)}
	}
	return nil
}

// info is `GET /info`.
func (c *client) info(ctx context.Context) (status, error) {
	var s status
	err := c.call(ctx, http.MethodGet, "/info", nil, nil, &s)
	return s, err
}

// addStack is `POST /stacks` (dryRun: `?dry_run=true`).
func (c *client) addStack(ctx context.Context, target stackRequest, dryRun bool) (stackInfo, error) {
	var q url.Values
	if dryRun {
		q = url.Values{"dry_run": {"true"}}
	}
	var s stackInfo
	err := c.call(ctx, http.MethodPost, "/stacks", q, target, &s)
	return s, err
}

// dryRunRaw is `POST /stacks?dry_run=true`, its answer as the daemon wrote it.
func (c *client) dryRunRaw(ctx context.Context, target stackRequest) (json.RawMessage, error) {
	var raw json.RawMessage
	err := c.call(ctx, http.MethodPost, "/stacks", url.Values{"dry_run": {"true"}}, target, &raw)
	return raw, err
}

// stacks is `GET /stacks`.
func (c *client) stacks(ctx context.Context) ([]stackInfo, error) {
	var s []stackInfo
	err := c.call(ctx, http.MethodGet, "/stacks", nil, nil, &s)
	return s, err
}

// stack is `GET /stacks/{stack}`.
func (c *client) stack(ctx context.Context, name string) (stackInfo, error) {
	var s stackInfo
	err := c.call(ctx, http.MethodGet, "/stacks/"+url.PathEscape(name), nil, nil, &s)
	return s, err
}

// up is `POST /stacks/{stack}/up`. The answer is the caller's: a StackInfo
// detached, an NDJSON stream of StackMessage attached.
func (c *client) up(ctx context.Context, name string, req stackUpRequest) (*http.Response, error) {
	return c.send(ctx, http.MethodPost, "/stacks/"+url.PathEscape(name)+"/up", nil, req)
}

// down is `POST /stacks/{stack}/down`.
func (c *client) down(ctx context.Context, name string, req stackDownRequest) (stackInfo, error) {
	var s stackInfo
	err := c.call(ctx, http.MethodPost, "/stacks/"+url.PathEscape(name)+"/down", nil, req, &s)
	return s, err
}

// logs is `GET /tunnels/{name}/logs`, an NDJSON stream of LogLine.
func (c *client) logs(ctx context.Context, tunnel string, follow bool) (*http.Response, error) {
	return c.send(ctx, http.MethodGet, "/tunnels/"+url.PathEscape(tunnel)+"/logs",
		url.Values{"follow": {strconv.FormatBool(follow)}}, nil)
}

// login is `POST /logins`, an NDJSON stream of LoginEvent.
func (c *client) login(ctx context.Context, req loginRequest) (*http.Response, error) {
	return c.send(ctx, http.MethodPost, "/logins", nil, req)
}

// answerLogin is `POST /logins/{id}/answer`.
func (c *client) answerLogin(ctx context.Context, id, answer string) error {
	return c.call(ctx, http.MethodPost, "/logins/"+url.PathEscape(id)+"/answer", nil, loginAnswer{Answer: answer}, nil)
}

// closeOnDone closes body once ctx ends, so a read blocked on a stream returns
// when the user presses Ctrl-C. Closing the stream is how a client ends it
// (the API's Streams section). The returned func stops the watch.
func closeOnDone(ctx context.Context, body io.Closer) func() {
	stop := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = body.Close()
		case <-stop:
		}
	}()
	return func() { close(stop) }
}
