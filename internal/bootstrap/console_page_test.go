//go:build integration

package bootstrap

import (
	"net/http"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/config"
)

// console_page_test.go covers where the console page is reachable from. The
// handler behaviour is tested in internal/console; what needs a real server is
// which hosts can see it (CN-003) and that it did not displace anything.

func TestTheConsolePageIsServedOnTheControlHost(t *testing.T) {
	ls := startServer(t, nil)

	for _, path := range []string{"/console", "/console/", "/console/mine", "/console/users"} {
		resp, body := ls.do(t, http.MethodGet, path, "control.example.com", nil)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET %s = %d, want 200 (%s)", path, resp.StatusCode, body)
			continue
		}
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
			t.Errorf("GET %s Content-Type = %q, want html", path, ct)
		}
		// CN-074 travels with the page wherever it is served from.
		if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") {
			t.Errorf("GET %s CSP = %q", path, csp)
		}
	}
}

// CN-003: the page is management surface, and a tunnel domain is a hostname
// its own user chose. Serving the console there would let anyone with a tunnel
// host a convincing copy of the deployment's login screen.
func TestTheConsolePageIsUnreachableThroughATunnelDomain(t *testing.T) {
	ls := startServer(t, nil)

	for _, host := range []string{"demo.tunnel.example.com", "tunnel.example.com"} {
		for _, path := range []string{"/console", "/console/", "/console/mine"} {
			resp, body := ls.do(t, http.MethodGet, path, host, nil)
			if resp.StatusCode == http.StatusOK {
				t.Fatalf("%s%s served the console through a tunnel domain (CN-003)", host, path)
			}
			if strings.Contains(string(body), "<!DOCTYPE") {
				t.Fatalf("%s%s returned a page: %s", host, path, body)
			}
		}
	}
}

// The page and the API are separate path spaces. Mounting one must not have
// shadowed the other, or the app would fetch its own index instead of JSON.
func TestThePageDoesNotShadowTheAPI(t *testing.T) {
	ls := startServer(t, nil)

	resp, body := ls.do(t, http.MethodGet, consoleAPI+"me", "control.example.com", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET %sme = %d, want 401 (%s)", consoleAPI, resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("the API answered %q; the page handler has taken its prefix", ct)
	}
}

func TestTheConsolePageIsAbsentWhenTheConsoleIsOff(t *testing.T) {
	off := false
	ls := startServer(t, func(cfg *config.Config) { cfg.Console.Enabled = &off })

	resp, _ := ls.do(t, http.MethodGet, "/console/", "control.example.com", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 with the console disabled", resp.StatusCode)
	}
}
