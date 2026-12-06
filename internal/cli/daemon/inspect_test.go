//go:build integration

package daemon

import (
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/inspect"
)

func inspectingSpec(name string, port int) *TunnelSpec {
	s := testSpec(name)
	s.ServicePort = port
	s.Inspect = &InspectSpec{Enabled: true}
	return s
}

func connectOK(t *testing.T, c *Client, spec *TunnelSpec) {
	t.Helper()
	mustOpen(t, c, spec)
}

// recordGet puts one finished GET in name's record, as the forwarder would.
func recordGet(t *testing.T, d *Daemon, name, path string) int64 {
	t.Helper()
	st, ok := d.inspectStore(name)
	if !ok {
		t.Fatalf("no record for %s", name)
	}
	c := st.Begin(inspect.Request{Method: "GET", Path: path, Header: map[string][]string{"Host": {"demo.example.com"}}})
	if c == nil {
		t.Fatalf("%s is not recording", name)
	}
	c.Response(200, map[string][]string{"Content-Type": {"text/plain"}}, nil)
	c.ResponseData([]byte("ok"))
	c.Finish(inspect.OutcomeOK, "")
	return c.ID()
}

// listIDs is `inspect NAME`: the ids of the listing, or the refusal.
func listIDs(t *testing.T, c *Client, name string) ([]int64, error) {
	t.Helper()
	l, err := c.Exchanges(testCtx(t), name, false)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for _, s := range l.Summaries {
		ids = append(ids, s.ID)
	}
	return ids, nil
}

func TestARecordOutlivesItsTunnelAndCarriesOnWhenItReopens(t *testing.T) {
	d, sock := startDaemon(t, Config{Dial: dialConnects("demo", "demo.example.com")})
	c := dialTest(t, sock)
	connectOK(t, c, inspectingSpec("demo", 3000))
	recordGet(t, d, "demo", "/a")
	recordGet(t, d, "demo", "/b")

	if ps, err := c.Tunnels(testCtx(t)); err != nil || len(ps) != 1 || !ps[0].Inspect {
		t.Fatalf("ps does not show the tunnel recording: %v %+v", err, ps)
	}
	if _, err := c.CloseTunnel(testCtx(t), "demo"); err != nil {
		t.Fatal(err)
	}
	ids, err := listIDs(t, c, "demo")
	if err != nil || len(ids) != 2 {
		t.Fatalf("after disconnect: %v %v", ids, err)
	}
	connectOK(t, c, inspectingSpec("demo", 3000))
	if id := recordGet(t, d, "demo", "/c"); id != 3 {
		t.Fatalf("reopened tunnel recorded #%d, want #3 (carrying on)", id)
	}
}

func TestATunnelThatNeverRecordedLeavesNoRecord(t *testing.T) {
	_, sock := startDaemon(t, Config{Dial: dialConnects("demo", "demo.example.com")})
	c := dialTest(t, sock)
	connectOK(t, c, testSpec("plain"))
	if ps := tunnels(t, c); len(ps) != 1 || ps[0].Inspect {
		t.Fatalf("a tunnel without inspect reports recording: %+v", ps)
	}
	if _, err := c.CloseTunnel(testCtx(t), "plain"); err != nil {
		t.Fatal(err)
	}
	_, err := listIDs(t, c, "plain")
	if err == nil {
		t.Fatal("inspect of a closed tunnel that never recorded succeeded")
	}
	if refused := refusal(t, err); refused.Code != ErrorNoSuchTunnel || refused.ExitCode != exitcode.UsageConfigError {
		t.Fatalf("inspect of a closed tunnel that never recorded = %+v", refused)
	}
}

func TestEnableTurnsRecordingOnForARunningTunnelOnly(t *testing.T) {
	d, sock := startDaemon(t, Config{Dial: dialConnects("demo", "demo.example.com")})
	c := dialTest(t, sock)
	connectOK(t, c, testSpec("later"))
	if st, _ := d.inspectStore("later"); st.Begin(inspect.Request{Method: "GET"}) != nil {
		t.Fatal("recording before --enable")
	}
	st, err := c.SetRecording(testCtx(t), "later", true)
	if err != nil || !st.Enabled {
		t.Fatalf("enable: %v %+v", err, st)
	}
	recordGet(t, d, "later", "/now")
	if st, err := c.ClearExchanges(testCtx(t), "later"); err != nil || st.Entries != 0 {
		t.Fatalf("clear: %v %+v", err, st)
	}
	_, err = c.SetRecording(testCtx(t), "nosuch", true)
	if err == nil {
		t.Fatal("enable of an unknown tunnel succeeded")
	}
	if refused := refusal(t, err); refused.Code != ErrorNoSuchTunnel {
		t.Fatalf("enable of an unknown tunnel = %+v", refused)
	}
}

func TestAReplayReachesTheApplicationAndIsRecordedBesideTheOriginal(t *testing.T) {
	seen := make(chan *http.Request, 4)
	bodies := make(chan string, 4)
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seen <- r
		bodies <- string(b)
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, "made")
	}))
	defer app.Close()
	port := app.Listener.Addr().(*net.TCPAddr).Port

	d, sock := startDaemon(t, Config{Dial: dialConnects("demo", "demo.example.com")})
	c := dialTest(t, sock)
	connectOK(t, c, inspectingSpec("shop", port))
	st, _ := d.inspectStore("shop")
	orig := st.Begin(inspect.Request{Method: "POST", Path: "/hook", Query: "a=1",
		Header: map[string][]string{"Host": {"shop.example.com"}, "Content-Length": {"7"},
			"X-Sig": {"one"}, "Accept": {"a/b", "c/d"}}})
	orig.SetRequestBody([]byte(`{"a":1}`))
	orig.Response(500, nil, nil)
	orig.Finish(inspect.OutcomeOK, "")

	ex, err := c.Replay(testCtx(t), "shop", orig.ID(),
		&ReplaySpec{Header: map[string][]string{"X-Sig": {"two"}}})
	if err != nil {
		t.Fatalf("replay: %v %+v", err, ex)
	}
	r := <-seen
	if r.Host != "shop.example.com" || r.URL.RawQuery != "a=1" || r.Header.Get("X-Sig") != "two" ||
		len(r.Header.Values("Accept")) != 2 || <-bodies != `{"a":1}` {
		t.Fatalf("application saw host %q query %q sig %q accept %q", r.Host, r.URL.RawQuery, r.Header.Get("X-Sig"), r.Header.Values("Accept"))
	}
	if ex.ReplayOf != orig.ID() || ex.Status != http.StatusCreated || string(ex.ResponseBody.Data) != "made" {
		t.Fatalf("replay recorded as %+v", ex)
	}

	// A body cut off when recorded cannot be sent as it was...
	big := st.Begin(inspect.Request{Method: "POST", Path: "/big"})
	big.SetRequestBody(make([]byte, inspect.DefaultLimits.BodyLimit+1))
	big.Finish(inspect.OutcomeOK, "")
	_, err = c.Replay(testCtx(t), "shop", big.ID(), nil)
	if refused := refusal(t, err); refused.Code != ErrorNotReplayable || refused.Message != "body_truncated" {
		t.Fatalf("replay of a cut-off body = %+v", refused)
	}
	// ...but can with a whole body in its place.
	ex, err = c.Replay(testCtx(t), "shop", big.ID(), &ReplaySpec{Body: []byte("whole"), BodySet: true})
	if err != nil || <-bodies != "whole" {
		t.Fatalf("replay with a replacement body = %v %+v", err, ex)
	}
	<-seen
}

func TestAReplayToAnApplicationThatIsDownSaysSo(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	d, sock := startDaemon(t, Config{Dial: dialConnects("demo", "demo.example.com")})
	c := dialTest(t, sock)
	connectOK(t, c, inspectingSpec("down", port))
	id := recordGet(t, d, "down", "/")
	_, err := c.Replay(testCtx(t), "down", id, nil)
	if refused := refusal(t, err); refused.Code != ErrorReplayFailed || refused.ExitCode != exitcode.LocalPortNotListen {
		t.Fatalf("replay to nothing = %+v", refused)
	}
}

// --- the inspector page ------------------------------------------------------

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func startWeb(t *testing.T, c *Client, port int) *WebInfo {
	t.Helper()
	web, err := c.OpenInspector(testCtx(t), port, "zh-TW")
	if err != nil {
		t.Fatalf("inspect web: %v %+v", err, web)
	}
	return &web
}

// browser is an HTTP client that keeps cookies and does not follow redirects
// off the page.
func browser(t *testing.T) *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar}
}

func get(t *testing.T, b *http.Client, u string, hdr map[string]string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	for k, v := range hdr {
		if k == "Host" {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	resp, err := b.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp
}

func post(t *testing.T, b *http.Client, u string, hdr map[string]string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, u, strings.NewReader("{}"))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := b.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp
}

func TestTheInspectorPageServesNothingWithoutASession(t *testing.T) {
	d, sock := startDaemon(t, Config{Dial: dialConnects("demo", "demo.example.com")})
	c := dialTest(t, sock)
	connectOK(t, c, inspectingSpec("demo", 3000))
	recordGet(t, d, "demo", "/secret")
	web := startWeb(t, c, freePort(t))
	if !web.Started || !strings.HasPrefix(web.Login, web.URL+"login?c=") || web.LoginTTLSeconds != 60 {
		t.Fatalf("web = %+v", web)
	}
	b := browser(t)
	for _, path := range []string{"", "api/tunnels", "api/tunnels/demo/exchanges/1", "assets/app.js"} {
		if r := get(t, b, web.URL+path, nil); r.StatusCode != http.StatusUnauthorized {
			t.Errorf("GET /%s without a session = %d, want 401", path, r.StatusCode)
		}
	}
	// The sign-in link works once.
	if r := get(t, b, web.Login, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("sign-in = %d", r.StatusCode)
	}
	if r := get(t, browser(t), web.Login, nil); r.StatusCode != http.StatusForbidden {
		t.Fatalf("the same link a second time = %d, want 403", r.StatusCode)
	}
	if r := get(t, b, web.URL+"api/tunnels/demo/exchanges/1", nil); r.StatusCode != http.StatusOK {
		t.Fatalf("signed in, GET exchange = %d", r.StatusCode)
	}
	u, _ := url.Parse(web.URL)
	cookies := b.Jar.Cookies(u)
	if len(cookies) != 1 || cookies[0].Name != "qalum_"+strconv.Itoa(web.Port) {
		t.Fatalf("cookies = %+v, want one named after the port", cookies)
	}
}

func TestTheInspectorPageRefusesAnotherHostAndForeignWrites(t *testing.T) {
	d, sock := startDaemon(t, Config{Dial: dialConnects("demo", "demo.example.com")})
	c := dialTest(t, sock)
	connectOK(t, c, inspectingSpec("demo", 3000))
	recordGet(t, d, "demo", "/x")
	web := startWeb(t, c, freePort(t))
	b := browser(t)
	get(t, b, web.Login, nil)

	// DNS rebinding: a hostile name pointed at 127.0.0.1 still says its name.
	if r := get(t, b, web.URL+"api/tunnels", map[string]string{"Host": "evil.example.com:" + strconv.Itoa(web.Port)}); r.StatusCode != http.StatusMisdirectedRequest {
		t.Fatalf("foreign Host = %d, want 421", r.StatusCode)
	}
	clear := web.URL + "api/tunnels/demo/clear"
	if r := post(t, b, clear, nil); r.StatusCode != http.StatusForbidden {
		t.Fatalf("POST without the page's header = %d, want 403", r.StatusCode)
	}
	if r := post(t, b, clear, map[string]string{csrfHeader: "1", "Origin": "https://evil.example.com"}); r.StatusCode != http.StatusForbidden {
		t.Fatalf("POST from another origin = %d, want 403", r.StatusCode)
	}
	if st, _ := d.inspectStore("demo"); len(st.List()) != 1 {
		t.Fatal("a refused clear cleared")
	}
	if r := post(t, b, clear, map[string]string{csrfHeader: "1", "Origin": strings.TrimSuffix(web.URL, "/")}); r.StatusCode != http.StatusOK {
		t.Fatalf("the page's own clear = %d", r.StatusCode)
	}

	// Revoking signs every browser out at once.
	revoked, err := c.RevokeInspectorSessions(testCtx(t))
	if err != nil || revoked.Revoked != 1 {
		t.Fatalf("revoke = %v %+v", err, revoked)
	}
	if r := get(t, b, web.URL+"api/tunnels", nil); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("after revoke = %d, want 401", r.StatusCode)
	}
}

func TestATakenPortIsReportedWithAFreeOneNearby(t *testing.T) {
	_, sock := startDaemon(t, Config{Dial: dialConnects("demo", "demo.example.com")})
	c := dialTest(t, sock)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	taken := ln.Addr().(*net.TCPAddr).Port
	_, err = c.OpenInspector(testCtx(t), taken, "")
	refused := refusal(t, err)
	if refused.Code != ErrorPortInUse || refused.Web == nil || refused.Web.Port != taken || refused.Web.FreePort <= taken {
		t.Fatalf("taken port = %+v (web %+v)", refused, refused.Web)
	}
	web := startWeb(t, c, refused.Web.FreePort)
	if web.Port != refused.Web.FreePort {
		t.Fatalf("started on %d, asked for %d", web.Port, refused.Web.FreePort)
	}
	// A page already running is reused whatever port is asked for.
	if again := startWeb(t, c, taken); again.Port != web.Port || again.Started {
		t.Fatalf("second request = %+v", again)
	}
}

func TestTheExportIsHARorQalumJSON(t *testing.T) {
	d, sock := startDaemon(t, Config{Dial: dialConnects("demo", "demo.example.com")})
	c := dialTest(t, sock)
	connectOK(t, c, inspectingSpec("demo", 3000))
	recordGet(t, d, "demo", "/x")
	web := startWeb(t, c, freePort(t))
	b := browser(t)
	get(t, b, web.Login, nil)
	for format, want := range map[string]string{"har": `"version": "1.2"`, "json": `"path": "/x"`} {
		resp, err := b.Get(web.URL + "api/tunnels/demo/export?format=" + format)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if !strings.Contains(string(body), want) || !strings.Contains(resp.Header.Get("Content-Disposition"), "."+format) {
			t.Fatalf("%s export: %s / %s", format, resp.Header.Get("Content-Disposition"), body[:min(len(body), 200)])
		}
	}
}
