package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/server/trust"
)

// access_log_test.go covers OBS-005: every public request is recorded with its
// correlation id, effective authority, the tunnel or app it resolved to, the
// resolved client IP with its trust determination, status and duration. The
// line carried neither the trust determination nor what the request resolved
// to, while the comment above it said "including trust determination".

func TestTheAccessLogRecordsTheRouteAndTheTrustDetermination(t *testing.T) {
	var buf bytes.Buffer
	one := 1
	cfg := config.Default()
	cfg.Server.Listen = "127.0.0.1:0"
	cfg.Server.AdminListen = "127.0.0.1:0"
	cfg.Control.Host = "control.example.com"
	cfg.Domains = []config.DomainConfig{{ID: "default", Host: "tunnel.example.com", Default: true}}
	cfg.Proxy.TrustedHopCount = &one
	s, err := New(cfg, slog.New(slog.NewJSONHandler(&buf, nil)))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	withDataPlane(s)
	s.SetTrustResolver(trust.NewResolver(trust.Config{TrustedHopCount: &one}))

	cases := []struct {
		name        string
		host        string
		xff         string
		wantIP      string
		wantTrusted bool
		wantRoute   string
		wantTunnel  string
	}{
		{"a tunnel, through the proxy", "demo.tunnel.example.com", "203.0.113.9", "203.0.113.9", true, "tunnel", "demo"},
		{"the control host, direct", "control.example.com", "", "172.31.250.2", false, "control", ""},
		{"an unknown host", "nowhere.example.org", "", "172.31.250.2", false, "none", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			buf.Reset()
			req := httptest.NewRequest(http.MethodGet, "http://"+c.host+"/x", nil)
			req.Host = c.host
			req.RemoteAddr = "172.31.250.2:5555"
			if c.xff != "" {
				req.Header.Set("X-Forwarded-For", c.xff)
			}
			s.publicMux().ServeHTTP(httptest.NewRecorder(), req)

			line := accessLine(t, &buf)
			if line["client_ip"] != c.wantIP || line["client_ip_trusted"] != c.wantTrusted {
				t.Errorf("client_ip=%v client_ip_trusted=%v, want %s %v (OBS-005)",
					line["client_ip"], line["client_ip_trusted"], c.wantIP, c.wantTrusted)
			}
			if line["route"] != c.wantRoute {
				t.Errorf("route=%v, want %s (OBS-005)", line["route"], c.wantRoute)
			}
			if tunnel, _ := line["tunnel"].(string); tunnel != c.wantTunnel {
				t.Errorf("tunnel=%q, want %q (OBS-005)", tunnel, c.wantTunnel)
			}
		})
	}
}

// accessLine returns the one http_request record in buf.
func accessLine(t *testing.T, buf *bytes.Buffer) map[string]any {
	t.Helper()
	var found map[string]any
	sc := bufio.NewScanner(bytes.NewReader(buf.Bytes()))
	for sc.Scan() {
		var rec map[string]any
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			t.Fatalf("log line is not JSON: %v (%s)", err, sc.Text())
		}
		if rec["msg"] == "http_request" {
			if found != nil {
				t.Fatalf("more than one http_request record:\n%s", buf.String())
			}
			found = rec
		}
	}
	if found == nil {
		t.Fatalf("no http_request record:\n%s", buf.String())
	}
	return found
}
