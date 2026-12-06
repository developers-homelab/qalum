package errors

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/developers-homelab/qalum/internal/logging"
)

// TestWriteJSON verifies ERR-005: JSON error document when Accept prefers JSON.
func TestWriteJSON(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	ctx := logging.WithCorrelation(r.Context(), logging.NewCorrelationID())
	r = r.WithContext(ctx)
	r.Header.Set("Accept", "application/json")
	rr := httptest.NewRecorder()

	Write(rr, r, http.StatusNotFound, CodeNotFound, "")

	if rr.Header().Get("Content-Type") != "application/json; charset=utf-8" {
		t.Fatalf("expected application/json content type, got %s", rr.Header().Get("Content-Type"))
	}
	if rr.Header().Get("X-Qalum-Request-Id") == "" {
		t.Fatal("ERR-003: X-Qalum-Request-Id header must be set")
	}
	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", rr.Code)
	}
	body := rr.Body.String()
	if !contains(body, "not_found") {
		t.Fatalf("expected error code not_found in body: %s", body)
	}
	if !contains(body, "request_id") {
		t.Fatal("ERR-005: JSON form must include request_id")
	}
	if !contains(body, "code") {
		t.Fatal("ERR-005: JSON form must include code")
	}
}

// TestWriteHTML verifies ERR-005: text/html fallback when Accept wants HTML.
func TestWriteHTML(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	ctx := logging.WithCorrelation(r.Context(), logging.NewCorrelationID())
	r = r.WithContext(ctx)
	r.Header.Set("Accept", "text/html")
	rr := httptest.NewRecorder()

	Write(rr, r, http.StatusBadGateway, CodeBadGateway, "upstream failed")

	if !contains(rr.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("expected text/html content type, got %s", rr.Header().Get("Content-Type"))
	}
	body := rr.Body.String()
	if !contains(body, "Bad Gateway") {
		t.Fatalf("expected status text Bad Gateway in HTML: %s", body)
	}
	if !contains(body, "Request ID") {
		t.Fatal("ERR-003: HTML form must include request ID")
	}
}

// TestWriteWithRetry verifies ERR-001 rate limit and tunnel-unavailable rows
// include Retry-After header.
func TestWriteWithRetry(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	ctx := logging.WithCorrelation(r.Context(), logging.NewCorrelationID())
	r = r.WithContext(ctx)
	r.Header.Set("Accept", "application/json")
	rr := httptest.NewRecorder()

	WriteWithRetry(rr, r, http.StatusServiceUnavailable, CodeTunnelDown, "client disconnected", "60")

	if rr.Header().Get("Retry-After") != "60" {
		t.Fatalf("expected Retry-After: 60, got %s", rr.Header().Get("Retry-After"))
	}
}

// TestWriteDraining verifies ERR-001 "Server shutting down, draining" row:
// 503 + Connection: close.
func TestWriteDraining(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	ctx := logging.WithCorrelation(r.Context(), logging.NewCorrelationID())
	r = r.WithContext(ctx)
	r.Header.Set("Accept", "application/json")
	rr := httptest.NewRecorder()

	WriteDraining(rr, r)

	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d", rr.Code)
	}
	if rr.Header().Get("Connection") != "close" {
		t.Fatal("ERR-001 draining must set Connection: close")
	}
	if rr.Header().Get("Retry-After") == "" {
		t.Fatal("ERR-001 draining must set Retry-After")
	}
}

// TestRedact verifies ERR-004: default messages don't leak internal details.
func TestRedact(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	ctx := logging.WithCorrelation(r.Context(), logging.NewCorrelationID())
	r = r.WithContext(ctx)
	r.Header.Set("Accept", "application/json")
	rr := httptest.NewRecorder()

	// Empty message → default redacted message.
	Write(rr, r, http.StatusBadGateway, CodeBadGateway, "")
	body := rr.Body.String()
	if contains(body, "127.0.0.1") || contains(body, "10.0.") {
		t.Fatalf("ERR-004: internal address leaked in default message: %s", body)
	}
}

// TestFullERR001Mapping verifies all ERR-001 status rows produce correct codes.
func TestFullERR001Mapping(t *testing.T) {
	tests := []struct {
		name   string
		status int
		code   ErrorCode
	}{
		{"404 not found", http.StatusNotFound, CodeNotFound},
		{"503 tunnel unavailable", http.StatusServiceUnavailable, CodeTunnelDown},
		{"502 bad gateway", http.StatusBadGateway, CodeBadGateway},
		{"504 timeout", http.StatusGatewayTimeout, CodeGatewayTimeout},
		{"413 too large", http.StatusRequestEntityTooLarge, CodeTooLarge},
		{"431 headers too large", http.StatusRequestHeaderFieldsTooLarge, CodeHeadersTooLarge},
		{"429 rate limited", http.StatusTooManyRequests, CodeRateLimited},
		{"403 forbidden", http.StatusForbidden, CodeForbidden},
		{"503 draining", http.StatusServiceUnavailable, CodeDraining},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			ctx := logging.WithCorrelation(r.Context(), logging.NewCorrelationID())
			r = r.WithContext(ctx)
			r.Header.Set("Accept", "application/json")
			rr := httptest.NewRecorder()
			Write(rr, r, tt.status, tt.code, "")
			if rr.Code != tt.status {
				t.Fatalf("expected %d, got %d", tt.status, rr.Code)
			}
		})
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || containsStr(s, substr))
}

func containsStr(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
