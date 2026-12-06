package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func addsShop(h *harness) {
	h.f.answer("POST /stacks", func() *http.Response { return jsonResponse(http.StatusCreated, shop()) })
}

func upShop() stackInfo {
	s := shop()
	s.Connections[0].State = "connected"
	s.Connections[0].Tunnel = &tunnelInfo{Name: "shop-api", State: "connected", Public: "https://shop-api.example.com"}
	s.Connections[1].State = "connected"
	s.Connections[1].Tunnel = &tunnelInfo{Name: "shop-web", State: "connected", Public: "https://shop.example.com"}
	return s
}

func TestUpDetachedAddsTheStackThenOpensItAndPrintsTheTable(t *testing.T) {
	h := newHarness(t)
	addsShop(h)
	h.f.answer("POST /stacks/shop/up", func() *http.Response { return jsonResponse(http.StatusOK, upShop()) })

	if code := h.exec("compose", "up", "-d", "--profile", "debug", "--server", "work", "web"); code != exitOK {
		t.Fatalf("exit %d: %s", code, h.stderr.String())
	}
	add := h.f.sent("POST /stacks")
	if len(add) != 1 || add[0].Query != "" {
		t.Fatalf("POST /stacks: %+v", add)
	}
	var target stackRequest
	decodeBody(t, add[0].Body, &target)
	if target != (stackRequest{Dir: testDir("shop", "web")}) {
		t.Fatalf("stack request %+v: want the working directory as dir", target)
	}
	up := h.f.sent("POST /stacks/shop/up")
	if len(up) != 1 {
		t.Fatalf("up requests: %d", len(up))
	}
	var req stackUpRequest
	decodeBody(t, up[0].Body, &req)
	want := stackUpRequest{Connections: []string{"web"}, Profiles: []string{"debug"}, Server: "work", Detach: true}
	if !reflect.DeepEqual(req, want) {
		t.Fatalf("up request %+v, want %+v", req, want)
	}
	out := h.stdout.String()
	for _, s := range []string{"stack shop is up", "CONNECTION", "shop-web", "connected", "https://shop.example.com"} {
		if !strings.Contains(out, s) {
			t.Errorf("stdout lacks %q:\n%s", s, out)
		}
	}
}

func TestEveryRequestNamesTheDaemonHostAndNoOrigin(t *testing.T) {
	h := newHarness(t)
	addsShop(h)
	h.f.answer("POST /stacks/shop/up", func() *http.Response { return jsonResponse(http.StatusOK, upShop()) })
	h.exec("compose", "up", "-d")
	if len(h.f.requests) < 4 {
		t.Fatalf("requests: %+v", h.f.requests)
	}
	for _, r := range h.f.requests {
		if r.Host != apiHost || r.Origin != "" {
			t.Errorf("%s %s: Host %q, Origin/Referer %q", r.Method, r.Path, r.Host, r.Origin)
		}
	}
	if h.f.requests[0].Path != "/_ping" || h.f.requests[1].Path != "/info" {
		t.Errorf("the first requests are %s, %s; want /_ping, then /info", h.f.requests[0].Path, h.f.requests[1].Path)
	}
}

func TestUpWithAFileSendsItAbsolute(t *testing.T) {
	h := newHarness(t)
	addsShop(h)
	h.f.answer("POST /stacks/shop/up", func() *http.Response { return jsonResponse(http.StatusOK, upShop()) })
	if code := h.exec("compose", "-f", "../qalum-compose.yaml", "up", "-d"); code != exitOK {
		t.Fatalf("exit %d: %s", code, h.stderr.String())
	}
	var target stackRequest
	decodeBody(t, h.f.sent("POST /stacks")[0].Body, &target)
	if target != (stackRequest{File: testDir("shop", "qalum-compose.yaml")}) {
		t.Fatalf("stack request %+v", target)
	}
}

func TestUpAttachedPrintsTheStreamAndEndsWithTheDaemonsExitCode(t *testing.T) {
	h := newHarness(t)
	addsShop(h)
	h.f.answer("POST /stacks/shop/up", func() *http.Response {
		return ndjsonResponse(
			stackMessage{Connection: "api", Tunnel: &tunnelInfo{Name: "shop-api", State: "connecting"}},
			stackMessage{Connection: "api", Tunnel: &tunnelInfo{Name: "shop-api", State: "connected", Public: "https://shop-api.example.com", Local: 8080}},
			stackMessage{Connection: "api", Tunnel: &tunnelInfo{Name: "shop-api", State: "connected", Public: "https://shop-api.example.com", Local: 8080}},
			stackMessage{Connection: "api", Log: &logLine{Name: "shop-api", Ts: "2026-11-30T10:00:01Z", Text: "GET / 200 3ms"}},
			stackMessage{End: &stackEnd{Connection: "web", Error: "the console closed this tunnel", ExitCode: 5}},
		)
	})
	if code := h.exec("compose", "up"); code != 5 {
		t.Fatalf("exit %d, want the end's 5: %s", code, h.stderr.String())
	}
	var req stackUpRequest
	decodeBody(t, h.f.sent("POST /stacks/shop/up")[0].Body, &req)
	if req.Detach {
		t.Fatal("compose up is attached unless -d (ST-022), and the API's default is detached: detach must be sent false")
	}
	out := h.stdout.String()
	want := "" +
		"api | connecting\n" +
		"api | connected  https://shop-api.example.com → 127.0.0.1:8080\n" +
		"api | GET / 200 3ms\n"
	if out != want {
		t.Fatalf("stdout\n%q\nwant\n%q", out, want)
	}
	if !strings.Contains(h.stderr.String(), "web: the console closed this tunnel") {
		t.Fatalf("stderr: %q", h.stderr.String())
	}
}

func TestUpAttachedEndsCleanlyWhenTheDaemonStops(t *testing.T) {
	h := newHarness(t)
	addsShop(h)
	h.f.answer("POST /stacks/shop/up", func() *http.Response {
		return ndjsonResponse(stackMessage{End: &stackEnd{Shutdown: true}})
	})
	if code := h.exec("compose", "up"); code != exitOK {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(h.stderr.String(), "daemon stopped") {
		t.Fatalf("stderr: %q", h.stderr.String())
	}
}

func TestUpAttachedStreamThatEndsWithoutAWordFails(t *testing.T) {
	h := newHarness(t)
	addsShop(h)
	h.f.answer("POST /stacks/shop/up", func() *http.Response { return ndjsonResponse() })
	if code := h.exec("compose", "up"); code != exitFailure {
		t.Fatalf("exit %d", code)
	}
}

// Ctrl-C closes the stream: that is what tells the daemon to close the tunnels
// this run opened (ST-022).
func TestCtrlCClosesTheAttachedStream(t *testing.T) {
	h := newHarness(t)
	addsShop(h)
	pr, pw := io.Pipe()
	started := make(chan struct{})
	h.f.on("POST /stacks/shop/up", func(*http.Request, []byte) *http.Response {
		close(started)
		return streamResponse(pr)
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wrote := make(chan error, 1)
	go func() {
		<-started
		// One line, read by the plugin; then Ctrl-C.
		_, err := pw.Write([]byte(`{"connection":"api","tunnel":{"name":"shop-api","state":"connected","public":"https://a.example.com","local":8080}}` + "\n"))
		if err != nil {
			wrote <- err
			return
		}
		cancel()
		// The plugin closes its end; writing more then fails.
		var werr error
		for werr == nil {
			_, werr = pw.Write([]byte("{}\n"))
		}
		wrote <- werr
	}()
	if code := h.execCtx(ctx, "compose", "up"); code != exitInterrupted {
		t.Fatalf("exit %d, want %d", code, exitInterrupted)
	}
	if err := <-wrote; !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("after Ctrl-C the stream must be closed; the daemon's write got %v", err)
	}
	if !strings.Contains(h.stderr.String(), "closing the tunnels this run of shop opened") {
		t.Fatalf("stderr: %q", h.stderr.String())
	}
}

func ambiguous() *http.Response {
	return jsonResponse(http.StatusConflict, apiError{
		Message: "more than one server listens", Code: codeAutoPortAmbiguous, ExitCode: 2, Connection: "web",
		Candidates: []autoCandidate{
			{Port: 5173, Host: "127.0.0.1", PID: 777, Process: "node", Cwd: testDir("shop", "web")},
			{Port: 9229, Host: "127.0.0.1", PID: 888, Process: "node", Cwd: testDir("shop", "web")},
		},
	})
}

func TestAmbiguousAutoPortAsksAndSendsThePIDChosen(t *testing.T) {
	h := newHarness(t)
	addsShop(h)
	h.f.answer("POST /stacks/shop/up", ambiguous, func() *http.Response { return jsonResponse(http.StatusOK, upShop()) })
	h.env.stdin = strings.NewReader("x\n2\n")
	if code := h.exec("--interactive", "compose", "up", "-d"); code != exitOK {
		t.Fatalf("exit %d: %s", code, h.stderr.String())
	}
	up := h.f.sent("POST /stacks/shop/up")
	if len(up) != 2 {
		t.Fatalf("up requests: %d", len(up))
	}
	var first, again stackUpRequest
	decodeBody(t, up[0].Body, &first)
	decodeBody(t, up[1].Body, &again)
	if first.Pids != nil {
		t.Errorf("first request carries pids %v", first.Pids)
	}
	if !reflect.DeepEqual(again.Pids, map[string]int{"web": 888}) || !again.Detach {
		t.Errorf("second request %+v, want pids {web: 888}", again)
	}
	errOut := h.stderr.String()
	for _, s := range []string{"web: more than one server", "1. 127.0.0.1:5173  PID 777 node", "2. 127.0.0.1:9229  PID 888 node", "'x' is not a choice"} {
		if !strings.Contains(errOut, s) {
			t.Errorf("stderr lacks %q:\n%s", s, errOut)
		}
	}
}

func TestAmbiguousAutoPortWithoutATerminalListsAndFails(t *testing.T) {
	h := newHarness(t)
	addsShop(h)
	h.f.answer("POST /stacks/shop/up", ambiguous)
	if code := h.exec("compose", "up"); code != exitUsage {
		t.Fatalf("exit %d, want %d", code, exitUsage)
	}
	if n := len(h.f.sent("POST /stacks/shop/up")); n != 1 {
		t.Fatalf("up requests: %d, want 1", n)
	}
	errOut := h.stderr.String()
	for _, s := range []string{"PID 777", "PID 888", "serviceDir or servicePortRange"} {
		if !strings.Contains(errOut, s) {
			t.Errorf("stderr lacks %q:\n%s", s, errOut)
		}
	}
}

// notLoggedIn is the refusal as API 1.2 words it: `server` names the server
// without a key by name and address.
func notLoggedIn() *http.Response {
	return jsonResponse(http.StatusUnauthorized, apiError{
		Message: `no device key for server "staging"; run qalum login staging`, Code: codeNotLoggedIn, ExitCode: 3, Connection: "api",
		Server: &serverRequest{Name: "staging", Host: "https://staging.example.com"},
	})
}

// notLoggedInUnnamed is the refusal without `server`.
func notLoggedInUnnamed() *http.Response {
	return jsonResponse(http.StatusUnauthorized, apiError{
		Message: `no device key for server "staging"`, Code: codeNotLoggedIn, ExitCode: 3, Connection: "api",
	})
}

func TestNotLoggedInLogsInThroughTheDaemonThenAsksAgain(t *testing.T) {
	h := newHarness(t)
	addsShop(h)
	h.f.answer("POST /stacks/shop/up", notLoggedIn, func() *http.Response { return jsonResponse(http.StatusOK, upShop()) })
	pr, pw := io.Pipe()
	answered := make(chan string, 1)
	h.f.on("POST /logins", func(*http.Request, []byte) *http.Response { return streamResponse(pr) })
	h.f.on("POST /logins/L1/answer", func(_ *http.Request, body []byte) *http.Response {
		answered <- string(body)
		return respond(http.StatusNoContent, "text/plain", "")
	})
	h.env.stdin = strings.NewReader("ABCD-EFGH\n")
	go func() {
		writeLine(t, pw, loginEvent{Type: "started", ID: "L1"})
		writeLine(t, pw, loginEvent{Type: "message", Stream: "err", Text: "registering this device"})
		writeLine(t, pw, loginEvent{Type: "approve", URL: "https://tunnel.example.com/device?c=1", Fingerprint: "SHA256:abc"})
		writeLine(t, pw, loginEvent{Type: "question", Question: "code"})
		<-answered
		writeLine(t, pw, loginEvent{Type: "done", Server: "staging"})
		_ = pw.Close()
	}()
	if code := h.exec("--interactive", "compose", "up", "-d"); code != exitOK {
		t.Fatalf("exit %d: %s", code, h.stderr.String())
	}
	logins := h.f.sent("POST /logins")
	if len(logins) != 1 {
		t.Fatalf("logins: %d", len(logins))
	}
	var lr loginRequest
	decodeBody(t, logins[0].Body, &lr)
	if lr != (loginRequest{Server: "https://staging.example.com", Name: "staging", Lang: "en"}) {
		t.Fatalf("login request %+v: want the refusal's server, its address as server and its name as name", lr)
	}
	var ans loginAnswer
	decodeBody(t, h.f.sent("POST /logins/L1/answer")[0].Body, &ans)
	if ans.Answer != "ABCD-EFGH" {
		t.Fatalf("answer %q", ans.Answer)
	}
	if n := len(h.f.sent("POST /stacks/shop/up")); n != 2 {
		t.Fatalf("up requests: %d, want 2", n)
	}
	errOut := h.stderr.String()
	for _, s := range []string{"logging in to staging", "https://tunnel.example.com/device?c=1", "SHA256:abc", "registering this device", "confirmation code", "logged in to staging"} {
		if !strings.Contains(errOut, s) {
			t.Errorf("stderr lacks %q:\n%s", s, errOut)
		}
	}
}

func TestNotLoggedInWithoutATerminalSaysWhichServerAndFails(t *testing.T) {
	h := newHarness(t)
	addsShop(h)
	h.f.answer("POST /stacks/shop/up", notLoggedIn)
	if code := h.exec("compose", "up"); code != 3 {
		t.Fatalf("exit %d, want the daemon's 3", code)
	}
	if len(h.f.sent("POST /logins")) != 0 {
		t.Fatal("logged in without being able to ask")
	}
	errOut := h.stderr.String()
	for _, s := range []string{"api: the server has no key", "Log in to staging first", "qalum login https://staging.example.com --name staging"} {
		if !strings.Contains(errOut, s) {
			t.Errorf("stderr lacks %q:\n%s", s, errOut)
		}
	}
}

// A refusal without `server` falls back to a saved server's name: --server,
// else the file's currentServer.
func TestNotLoggedInWithoutTheServerFallsBackToTheNameAskedFor(t *testing.T) {
	for _, c := range []struct {
		args []string
		want loginRequest
	}{
		{[]string{"--interactive", "compose", "up", "-d"}, loginRequest{Server: "staging", Lang: "en"}},
		{[]string{"--interactive", "compose", "up", "-d", "--server", "work"}, loginRequest{Server: "work", Lang: "en"}},
	} {
		h := newHarness(t)
		addsShop(h)
		h.f.answer("POST /stacks/shop/up", notLoggedInUnnamed, func() *http.Response { return jsonResponse(http.StatusOK, upShop()) })
		h.f.answer("POST /logins", func() *http.Response {
			return ndjsonResponse(loginEvent{Type: "started", ID: "L1"}, loginEvent{Type: "done", Server: c.want.Server})
		})
		if code := h.exec(c.args...); code != exitOK {
			t.Fatalf("%q: exit %d: %s", c.args, code, h.stderr.String())
		}
		var lr loginRequest
		decodeBody(t, h.f.sent("POST /logins")[0].Body, &lr)
		if lr != c.want {
			t.Errorf("%q: login request %+v, want %+v", c.args, lr, c.want)
		}
	}

	h := newHarness(t)
	addsShop(h)
	h.f.answer("POST /stacks/shop/up", notLoggedInUnnamed)
	if code := h.exec("compose", "up", "--server", "work"); code != 3 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(h.stderr.String(), "qalum login work\n") {
		t.Fatalf("stderr: %s", h.stderr.String())
	}
}

func TestLoginTargetPrefersTheRefusalsServer(t *testing.T) {
	st := shop()
	cases := []struct {
		e    *apiError
		req  stackUpRequest
		want loginRequest
	}{
		{&apiError{Server: &serverRequest{Name: "staging", Host: "https://staging.example.com"}, Tunnel: &tunnelInfo{Server: "other"}},
			stackUpRequest{Server: "work"}, loginRequest{Server: "https://staging.example.com", Name: "staging"}},
		{&apiError{Server: &serverRequest{Host: "https://h.example.com"}}, stackUpRequest{}, loginRequest{Server: "https://h.example.com"}},
		{&apiError{Server: &serverRequest{Name: "x"}, Tunnel: &tunnelInfo{Server: "t"}}, stackUpRequest{}, loginRequest{Server: "t"}},
		{&apiError{}, stackUpRequest{Server: "work"}, loginRequest{Server: "work"}},
		{&apiError{}, stackUpRequest{}, loginRequest{Server: "staging"}},
	}
	for i, c := range cases {
		if got := loginTargetOf(c.e, c.req, st); got != c.want {
			t.Errorf("case %d: %+v, want %+v", i, got, c.want)
		}
	}
}

func TestALoginThatFailsEndsWithItsExitCode(t *testing.T) {
	h := newHarness(t)
	addsShop(h)
	h.f.answer("POST /stacks/shop/up", notLoggedIn)
	h.f.answer("POST /logins", func() *http.Response {
		return ndjsonResponse(loginEvent{Type: "started", ID: "L1"}, loginEvent{Type: "error", Error: "the approval was rejected", ErrorCode: "rejected", ExitCode: 3})
	})
	if code := h.exec("--interactive", "compose", "up"); code != 3 {
		t.Fatalf("exit %d", code)
	}
	if n := len(h.f.sent("POST /stacks/shop/up")); n != 1 {
		t.Fatalf("up requests: %d, want 1", n)
	}
	if !strings.Contains(h.stderr.String(), "could not log in to staging: the approval was rejected") {
		t.Fatalf("stderr: %s", h.stderr.String())
	}
}

func TestDaemonNotRunningSaysHowToStartIt(t *testing.T) {
	h := newHarness(t)
	h.env.connect = func() (*client, string, error) {
		return &client{hc: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errNoDaemon
		})}}, "test-endpoint", nil
	}
	if code := h.exec("compose", "ps"); code != exitFailure {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(h.stderr.String(), "not running") || !strings.Contains(h.stderr.String(), "qalum daemon start") {
		t.Fatalf("stderr: %q", h.stderr.String())
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestADaemonWithoutAPI12IsAskedToRestart(t *testing.T) {
	h := newHarness(t)
	h.f.apiMax = "1.1"
	if code := h.exec("compose", "ps"); code != exitFailure {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(h.stderr.String(), "API 1.0 to 1.1") || !strings.Contains(h.stderr.String(), "qalum daemon restart") {
		t.Fatalf("stderr: %q", h.stderr.String())
	}
	if len(h.f.requests) != 1 {
		t.Fatalf("after the ping: %+v", h.f.requests)
	}
}

func TestRefusalsEndWithTheDaemonsExitCodeAndAreWorded(t *testing.T) {
	h := newHarness(t)
	h.f.answer("POST /stacks", func() *http.Response {
		return jsonResponse(http.StatusBadRequest, apiError{Message: "qalum-compose.yaml:7: unknown key servics", Code: codeStackInvalid, ExitCode: 2})
	})
	if code := h.exec("compose", "up"); code != exitUsage {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(h.stderr.String(), "the stack file is not valid: qalum-compose.yaml:7: unknown key servics") {
		t.Fatalf("stderr: %q", h.stderr.String())
	}
}

func TestTheDaemonsLanguageIsUsedUnlessTheCommandLineSaysOtherwise(t *testing.T) {
	h := newHarness(t)
	h.f.info = status{Language: "zh-TW"}
	addsShop(h)
	h.f.answer("POST /stacks/shop/up", func() *http.Response { return jsonResponse(http.StatusOK, upShop()) })
	h.exec("compose", "up", "-d")
	if !strings.Contains(h.stdout.String(), "連線組 shop 已開啟") {
		t.Fatalf("stdout: %q", h.stdout.String())
	}

	h = newHarness(t)
	h.f.info = status{Language: "zh-TW"}
	addsShop(h)
	h.f.answer("POST /stacks/shop/up", func() *http.Response { return jsonResponse(http.StatusOK, upShop()) })
	h.exec("--lang", "ja", "compose", "up", "-d")
	if !strings.Contains(h.stdout.String(), "スタック shop を開きました") {
		t.Fatalf("stdout: %q", h.stdout.String())
	}
}

func TestTheDaemonsInteractiveFalseStopsAsking(t *testing.T) {
	h := newHarness(t)
	h.f.info = status{Interactive: "false"}
	h.env.stdinTTY = true
	addsShop(h)
	h.f.answer("POST /stacks/shop/up", ambiguous)
	if code := h.exec("compose", "up"); code != exitUsage {
		t.Fatalf("exit %d", code)
	}
}

func dryRunShop(h *harness) {
	h.f.on("POST /stacks", func(r *http.Request, _ []byte) *http.Response {
		if r.URL.Query().Get("dry_run") != "true" {
			h.f.t.Errorf("POST /stacks without dry_run: this command must not add the stack")
		}
		return jsonResponse(http.StatusOK, shop())
	})
}

func TestDownClosesTheStackAndSaysWhatIsLeft(t *testing.T) {
	h := newHarness(t)
	dryRunShop(h)
	h.f.answer("POST /stacks/shop/down", func() *http.Response {
		s := shop()
		s.Orphans = []tunnelInfo{{Name: "shop-old", StackConnection: "old", State: "connected"}}
		return jsonResponse(http.StatusOK, s)
	})
	if code := h.exec("compose", "down"); code != exitOK {
		t.Fatalf("exit %d: %s", code, h.stderr.String())
	}
	var req stackDownRequest
	decodeBody(t, h.f.sent("POST /stacks/shop/down")[0].Body, &req)
	if req.RemoveOrphans {
		t.Fatal("remove_orphans sent without --remove-orphans")
	}
	if !strings.Contains(h.stdout.String(), "stack shop is down") || !strings.Contains(h.stderr.String(), "1 tunnel of this stack is no longer in the file") {
		t.Fatalf("stdout %q stderr %q", h.stdout.String(), h.stderr.String())
	}

	h = newHarness(t)
	dryRunShop(h)
	h.f.answer("POST /stacks/shop/down", func() *http.Response { return jsonResponse(http.StatusOK, shop()) })
	h.exec("compose", "down", "--remove-orphans")
	decodeBody(t, h.f.sent("POST /stacks/shop/down")[0].Body, &req)
	if !req.RemoveOrphans {
		t.Fatal("--remove-orphans not sent")
	}
}

// ST-011: a file that is gone or invalid is still a stack; down finds it
// among the daemon's stacks and closes it.
func TestDownFindsAStackWhoseFileIsNoLongerValid(t *testing.T) {
	h := newHarness(t)
	h.f.answer("POST /stacks", func() *http.Response {
		return jsonResponse(http.StatusBadRequest, apiError{Message: "broken", Code: codeStackInvalid, ExitCode: 2})
	})
	h.f.answer("GET /stacks", func() *http.Response {
		other := stackInfo{Name: "other", File: testDir("other", "qalum-compose.yaml"), Dir: testDir("other")}
		outer := stackInfo{Name: "outer", File: testDir("qalum-compose.yaml"), Dir: testDir()}
		return jsonResponse(http.StatusOK, []stackInfo{other, outer, shop()})
	})
	h.f.answer("POST /stacks/shop/down", func() *http.Response { return jsonResponse(http.StatusOK, shop()) })
	if code := h.exec("compose", "down"); code != exitOK {
		t.Fatalf("exit %d: %s", code, h.stderr.String())
	}
	if len(h.f.sent("POST /stacks/shop/down")) != 1 {
		t.Fatalf("the nearest stack above the directory was not taken down: %+v", h.f.requests)
	}
}

func TestDownOfAStackNeverAddedIsNothingToDo(t *testing.T) {
	h := newHarness(t)
	dryRunShop(h)
	h.f.answer("POST /stacks/shop/down", func() *http.Response {
		return jsonResponse(http.StatusNotFound, apiError{Message: "no stack", Code: codeStackNotFound, ExitCode: 2})
	})
	if code := h.exec("compose", "down"); code != exitOK {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(h.stderr.String(), "not added") {
		t.Fatalf("stderr: %q", h.stderr.String())
	}
}

func TestPsPrintsEachConnectionAndOrphan(t *testing.T) {
	h := newHarness(t)
	h.f.info = status{Language: "zh-TW"}
	dryRunShop(h)
	h.f.answer("GET /stacks/shop", func() *http.Response {
		s := upShop()
		s.Connections[1].State = "reconnecting"
		s.Connections[1].Tunnel.Public = ""
		s.Orphans = []tunnelInfo{{Name: "shop-old", StackConnection: "old", State: "connected", Public: "https://old.example.com"}}
		return jsonResponse(http.StatusOK, s)
	})
	if code := h.exec("compose", "ps"); code != exitOK {
		t.Fatalf("exit %d: %s", code, h.stderr.String())
	}
	want := "" +
		"連線           通道       狀態         公開網址\n" +
		"api            shop-api   已連線       https://shop-api.example.com\n" +
		"web            shop-web   重新連線中\n" +
		"old （孤兒）   shop-old   已連線       https://old.example.com\n"
	if h.stdout.String() != want {
		t.Fatalf("stdout\n%s\nwant\n%s", h.stdout.String(), want)
	}
}

func TestPsOfAStackNeverAddedShowsTheFilesConnections(t *testing.T) {
	h := newHarness(t)
	dryRunShop(h)
	h.f.answer("GET /stacks/shop", func() *http.Response {
		return jsonResponse(http.StatusNotFound, apiError{Message: "no stack", Code: codeStackNotFound, ExitCode: 2})
	})
	if code := h.exec("compose", "ps"); code != exitOK {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(h.stdout.String(), "shop-api   closed") || !strings.Contains(h.stderr.String(), "qalum compose up adds it") {
		t.Fatalf("stdout %q stderr %q", h.stdout.String(), h.stderr.String())
	}
}

func logsShop(h *harness) {
	dryRunShop(h)
	h.f.answer("GET /stacks/shop", func() *http.Response {
		s := upShop()
		s.Connections = append(s.Connections, stackConnection{Name: "inspector", TunnelName: "shop-inspector", State: "closed"})
		return jsonResponse(http.StatusOK, s)
	})
	h.f.answer("GET /tunnels/shop-api/logs", func() *http.Response {
		return ndjsonResponse(
			logLine{Name: "shop-api", Ts: "2026-11-30T10:00:01Z", Text: "api one"},
			logLine{Name: "shop-api", Ts: "2026-11-30T10:00:03Z", Text: "api three"},
		)
	})
	h.f.answer("GET /tunnels/shop-web/logs", func() *http.Response {
		return ndjsonResponse(logLine{Name: "shop-web", Ts: "2026-11-30T10:00:02Z", Text: "web two"})
	})
}

func TestLogsMergesTheOpenTunnelsInTimeOrder(t *testing.T) {
	h := newHarness(t)
	logsShop(h)
	if code := h.exec("compose", "logs"); code != exitOK {
		t.Fatalf("exit %d: %s", code, h.stderr.String())
	}
	want := "api | api one\nweb | web two\napi | api three\n"
	if h.stdout.String() != want {
		t.Fatalf("stdout %q, want %q", h.stdout.String(), want)
	}
	if q := h.f.sent("GET /tunnels/shop-api/logs")[0].Query; q != "follow=false" {
		t.Errorf("query %q", q)
	}
	if len(h.f.sent("GET /tunnels/shop-inspector/logs")) != 0 {
		t.Error("asked for the log of a closed connection")
	}
}

func TestLogsFollowsTheConnectionsNamed(t *testing.T) {
	h := newHarness(t)
	logsShop(h)
	if code := h.exec("compose", "logs", "-f", "web"); code != exitOK {
		t.Fatalf("exit %d: %s", code, h.stderr.String())
	}
	if h.stdout.String() != "web | web two\n" {
		t.Fatalf("stdout %q", h.stdout.String())
	}
	if q := h.f.sent("GET /tunnels/shop-web/logs")[0].Query; q != "follow=true" {
		t.Errorf("query %q", q)
	}
	if len(h.f.sent("GET /tunnels/shop-api/logs")) != 0 {
		t.Error("followed a connection not named")
	}
}

func TestLogsOfAConnectionNotInTheStackIsAUsageError(t *testing.T) {
	h := newHarness(t)
	logsShop(h)
	if code := h.exec("compose", "logs", "db"); code != exitUsage {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(h.stderr.String(), "db is not a connection of stack shop") {
		t.Fatalf("stderr %q", h.stderr.String())
	}
}

func TestConfigPrintsTheDryRunAsTheDaemonWroteIt(t *testing.T) {
	h := newHarness(t)
	h.f.on("POST /stacks", func(r *http.Request, _ []byte) *http.Response {
		if r.URL.Query().Get("dry_run") != "true" {
			t.Error("config must not add the stack")
		}
		return respond(http.StatusOK, "application/json", `{"name":"shop","file":"f","dir":"d","connections":[],"future_field":1}`)
	})
	if code := h.exec("compose", "config"); code != exitOK {
		t.Fatalf("exit %d: %s", code, h.stderr.String())
	}
	want := "{\n  \"name\": \"shop\",\n  \"file\": \"f\",\n  \"dir\": \"d\",\n  \"connections\": [],\n  \"future_field\": 1\n}\n"
	if h.stdout.String() != want {
		t.Fatalf("stdout %q", h.stdout.String())
	}
	for _, r := range h.f.requests {
		if strings.Contains(r.Path, "/up") {
			t.Fatalf("config opened something: %+v", r)
		}
	}
}

func TestMatchStackTakesTheFileOrTheNearestDirectoryAbove(t *testing.T) {
	list := []stackInfo{
		{Name: "outer", File: testDir("qalum-compose.yaml"), Dir: testDir()},
		{Name: "shop", File: testDir("shop", "qalum-compose.yaml"), Dir: testDir("shop")},
		{Name: "shopping", File: testDir("shopping", "qalum-compose.yaml"), Dir: testDir("shopping")},
	}
	cases := []struct {
		target stackRequest
		want   string
	}{
		{stackRequest{Dir: testDir("shop", "web")}, "shop"},
		{stackRequest{Dir: testDir("shop")}, "shop"},
		{stackRequest{Dir: testDir("shoppingcart")}, "outer"},
		{stackRequest{File: testDir("shopping", "qalum-compose.yaml")}, "shopping"},
		{stackRequest{File: testDir("shop", "other.yaml")}, ""},
	}
	for _, c := range cases {
		s, ok := matchStack(list, c.target)
		if (c.want == "") == ok || s.Name != c.want {
			t.Errorf("matchStack(%+v) = %q, %v; want %q", c.target, s.Name, ok, c.want)
		}
	}
}
