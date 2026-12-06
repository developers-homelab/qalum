package console

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

// spa_test.go covers how the page is served: the history fallback that makes a
// deep link survive a reload, the asset paths that must stay 404s, and the
// headers CN-074 requires.
//
// The frontend under test is a stand-in filesystem rather than the real build,
// because these are properties of the handler. Whether a real build is
// embedded at all is release_test.go.

func fakeApp() *SPAHandler {
	return &SPAHandler{Files: fstest.MapFS{
		"index.html":            &fstest.MapFile{Data: []byte("<!DOCTYPE html><title>console</title>")},
		"assets/app-abc123.js":  &fstest.MapFile{Data: []byte("export const x = 1")},
		"assets/app-abc123.css": &fstest.MapFile{Data: []byte(".a{}")},
	}}
}

func getPage(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

// CN-073: a deep link and a reload both land on the app. The router owns the
// path; the server cannot tell a real route from a mistyped one.
func TestADeepLinkServesTheApp(t *testing.T) {
	h := fakeApp()
	for _, path := range []string{
		PagePath,
		PagePath + "mine",
		PagePath + "users",
		PagePath + "connections",
		PagePath + "some/deep/route",
	} {
		rec := getPage(t, h, path)
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", path, rec.Code)
			continue
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
			t.Errorf("GET %s Content-Type = %q, want html", path, ct)
		}
		if !strings.Contains(rec.Body.String(), "console") {
			t.Errorf("GET %s did not serve the index", path)
		}
	}
}

// The other half of CN-073: a missing *asset* is a 404, not the index. Serving
// HTML where a script was requested produces a syntax error in the browser
// console and hides the real problem.
func TestAMissingAssetIsNotTheApp(t *testing.T) {
	h := fakeApp()
	for _, path := range []string{
		PagePath + "assets/gone-deadbeef.js",
		PagePath + "app.js",
		PagePath + "styles.css",
		PagePath + "favicon.ico",
	} {
		rec := getPage(t, h, path)
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "<!DOCTYPE") {
			t.Errorf("GET %s served HTML for a missing asset", path)
		}
	}
}

func TestAssetsAreServedWithTheirContent(t *testing.T) {
	h := fakeApp()
	rec := getPage(t, h, PagePath+"assets/app-abc123.js")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "export const x") {
		t.Fatalf("body = %q", rec.Body.String())
	}
	// Hashed names are immutable; index.html never is, or a deploy leaves
	// browsers running the previous app against the new API.
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Errorf("asset Cache-Control = %q, want immutable", cc)
	}
	index := getPage(t, h, PagePath)
	if cc := index.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("index Cache-Control = %q, want no-cache", cc)
	}
}

// A path that climbs out of the embedded filesystem must not reach anything.
func TestPathTraversalIsRefused(t *testing.T) {
	h := fakeApp()
	for _, path := range []string{
		PagePath + "../../../etc/passwd",
		PagePath + "..%2f..%2fsecret",
		PagePath + "./../assets.go",
	} {
		rec := getPage(t, h, path)
		if rec.Code == http.StatusOK && strings.Contains(rec.Body.String(), "package") {
			t.Fatalf("GET %s served a file from outside the app", path)
		}
	}
}

// CN-074: the policy has to be strict enough that an injected script has
// nowhere to run and nowhere to send anything.
func TestThePageCarriesItsSecurityHeaders(t *testing.T) {
	rec := getPage(t, fakeApp(), PagePath)

	csp := rec.Header().Get("Content-Security-Policy")
	for _, want := range []string{
		"default-src 'none'",
		"script-src 'self'",
		"style-src 'self'",
		"connect-src 'self'",
		"frame-ancestors 'none'",
		"base-uri 'none'",
		"form-action 'none'",
	} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP %q is missing %q", csp, want)
		}
	}
	// The build emits linked modules, so no exception is needed and none may
	// creep in: unsafe-inline would defeat the point of the policy.
	if strings.Contains(csp, "unsafe-inline") || strings.Contains(csp, "unsafe-eval") {
		t.Errorf("CSP %q carries an unsafe- exception", csp)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q", got)
	}
	if got := rec.Header().Get("Referrer-Policy"); got != "no-referrer" {
		t.Errorf("Referrer-Policy = %q", got)
	}
}

// CN-071: a binary built with no frontend still serves the API, and the page
// says what is missing rather than 404ing like a broken deployment.
func TestAnUnbuiltConsoleExplainsItself(t *testing.T) {
	h := &SPAHandler{}
	if h.Built() {
		t.Fatal("an empty handler reports a built frontend")
	}
	rec := getPage(t, h, PagePath)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"not built", "npm run build", "go build"} {
		if !strings.Contains(body, want) {
			t.Errorf("the placeholder page does not mention %q", want)
		}
	}
	// Still a page, still with the headers: an unbuilt console is not a
	// relaxed one.
	if csp := rec.Header().Get("Content-Security-Policy"); csp == "" {
		t.Error("the placeholder page has no CSP")
	}
}

func TestThePageRefusesTheWrongMethod(t *testing.T) {
	rec := httptest.NewRecorder()
	fakeApp().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, PagePath, nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST = %d, want 405", rec.Code)
	}
	if allow := rec.Header().Get("Allow"); allow != http.MethodGet {
		t.Errorf("Allow = %q, want GET", allow)
	}
}

func TestHeadServesTheHeadersWithoutTheBody(t *testing.T) {
	rec := httptest.NewRecorder()
	fakeApp().ServeHTTP(rec, httptest.NewRequest(http.MethodHead, PagePath, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("HEAD = %d, want 200", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("HEAD returned a body of %d bytes", rec.Body.Len())
	}
}
