package logging

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
)

// logging_extra_test.go covers OBS-004 (correlation identifier on every public
// request) and OBS-006 (no credentials, Authorization values, cookie values, or
// request bodies at default log levels).

func newBuffered(t *testing.T, redact bool) (*slog.Logger, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	return New(&Options{Level: slog.LevelDebug, RedactAuth: redact, Output: &buf}), &buf
}

// --- OBS-004: correlation identifier ---

func TestCorrelationIDIsRandomAndWideEnough(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 256; i++ {
		id := NewCorrelationID()
		if len(id) != 16 {
			t.Fatalf("id length = %d, want 16 hex chars (64 bits)", len(id))
		}
		if seen[id] {
			t.Fatal("correlation id collided")
		}
		seen[id] = true
	}
}

func TestCorrelationIDReachesEveryLogLine(t *testing.T) {
	logger, buf := newBuffered(t, true)
	ctx := WithCorrelation(context.Background(), "abc123")

	logger.InfoContext(ctx, "handled request", "status", 200)
	if !strings.Contains(buf.String(), "request_id=abc123") {
		t.Fatalf("log = %q, want request_id=abc123", buf.String())
	}
}

func TestWithCorrelationIgnoresAnEmptyID(t *testing.T) {
	ctx := WithCorrelation(context.Background(), "")
	if got := CorrelationFrom(ctx); got != "" {
		t.Fatalf("CorrelationFrom = %q, want empty", got)
	}
}

func TestCorrelationFromAnUnmarkedContext(t *testing.T) {
	if got := CorrelationFrom(context.Background()); got != "" {
		t.Fatalf("CorrelationFrom = %q, want empty", got)
	}
}

func TestLogLineWithoutACorrelationIDOmitsTheField(t *testing.T) {
	// A line logged outside a request must not carry an empty request_id that
	// looks like a lost correlation.
	logger, buf := newBuffered(t, true)
	logger.Info("startup complete")
	if strings.Contains(buf.String(), "request_id") {
		t.Fatalf("log = %q, want no request_id field", buf.String())
	}
}

// --- OBS-006: redaction ---

func TestSensitiveKeysAreRedacted(t *testing.T) {
	for _, key := range []string{
		"authorization", "Authorization", "AUTHORIZATION",
		"cookie", "Cookie", "set-cookie", "Set-Cookie",
		"password", "token", "secret",
		"api_key", "apikey", "bootstrap_token", "id_token", "refresh_token",
	} {
		logger, buf := newBuffered(t, true)
		logger.Info("request", key, "Bearer pth_k1_SUPERSECRET")

		if strings.Contains(buf.String(), "SUPERSECRET") {
			t.Errorf("key %q: value leaked into the log: %s", key, buf.String())
		}
		if !strings.Contains(buf.String(), "<redacted>") {
			t.Errorf("key %q: not redacted: %s", key, buf.String())
		}
	}
}

func TestRedactionKeepsTheKeyVisible(t *testing.T) {
	// An operator needs to see that a value existed, just not what it was.
	logger, buf := newBuffered(t, true)
	logger.Info("upgrade", "authorization", "Bearer pth_k1_secret")

	if !strings.Contains(buf.String(), "authorization=") {
		t.Fatalf("log = %q, want the key preserved", buf.String())
	}
}

func TestNonSensitiveKeysAreUntouched(t *testing.T) {
	logger, buf := newBuffered(t, true)
	logger.Info("request", "status", 200, "host", "demo.tunnel.example.com", "duration_ms", 12)

	out := buf.String()
	for _, want := range []string{"status=200", "demo.tunnel.example.com", "duration_ms=12"} {
		if !strings.Contains(out, want) {
			t.Errorf("log = %q, want %q preserved", out, want)
		}
	}
	if strings.Contains(out, "<redacted>") {
		t.Errorf("log = %q, ordinary fields were redacted", out)
	}
}

func TestRedactionCanBeDisabled(t *testing.T) {
	// Debugging builds may opt out; the default wiring does not.
	logger, buf := newBuffered(t, false)
	logger.Info("request", "authorization", "Bearer pth_k1_secret")
	if strings.Contains(buf.String(), "<redacted>") {
		t.Fatalf("log = %q, want no redaction when disabled", buf.String())
	}
}

func TestRequestBodiesAreRedacted(t *testing.T) {
	// OBS-006 names request bodies alongside credentials: a tunnelled app's
	// request body routinely carries tokens in query strings and form fields,
	// which is exactly the data-protection liability AUD-007 keeps out of the
	// audit store.
	for _, key := range []string{"body", "request_body", "payload"} {
		logger, buf := newBuffered(t, true)
		logger.Info("request", key, "username=dev&password=hunter2")

		if strings.Contains(buf.String(), "hunter2") {
			t.Errorf("key %q: request body logged in full: %s", key, buf.String())
		}
	}
}

func TestRedactionSurvivesWithAttrs(t *testing.T) {
	// A logger derived with .With() must keep redacting; losing it there is
	// how a redacting handler quietly stops redacting.
	logger, buf := newBuffered(t, true)
	derived := logger.With("component", "control-channel")
	derived.Info("upgrade", "authorization", "Bearer pth_k1_SUPERSECRET")

	out := buf.String()
	if strings.Contains(out, "SUPERSECRET") {
		t.Fatalf("derived logger leaked a credential: %s", out)
	}
	if !strings.Contains(out, "component=control-channel") {
		t.Fatalf("derived attrs lost: %s", out)
	}
}

func TestRedactionSurvivesWithGroup(t *testing.T) {
	logger, buf := newBuffered(t, true)
	grouped := logger.WithGroup("http")
	grouped.Info("upgrade", "authorization", "Bearer pth_k1_SUPERSECRET")

	if strings.Contains(buf.String(), "SUPERSECRET") {
		t.Fatalf("grouped logger leaked a credential: %s", buf.String())
	}
}

func TestCorrelationSurvivesWithAttrs(t *testing.T) {
	logger, buf := newBuffered(t, true)
	ctx := WithCorrelation(context.Background(), "abc123")
	logger.With("component", "data-plane").InfoContext(ctx, "forwarded")

	if !strings.Contains(buf.String(), "request_id=abc123") {
		t.Fatalf("log = %q, want the correlation id preserved", buf.String())
	}
}

func TestCountRedactedTracksRedactions(t *testing.T) {
	before := CountRedacted()
	logger, _ := newBuffered(t, true)
	logger.Info("request", "authorization", "Bearer x", "cookie", "session=y")

	if got := CountRedacted() - before; got != 2 {
		t.Fatalf("redactions = %d, want 2", got)
	}
}

// --- handler plumbing ---

func TestLevelIsHonoured(t *testing.T) {
	var buf bytes.Buffer
	logger := New(&Options{Level: slog.LevelWarn, Output: &buf})
	logger.Info("this should not appear")
	logger.Warn("this should appear")

	out := buf.String()
	if strings.Contains(out, "should not appear") {
		t.Errorf("log = %q, want the info line suppressed", out)
	}
	if !strings.Contains(out, "should appear") {
		t.Errorf("log = %q, want the warn line present", out)
	}
}

func TestDefaultLevelIsInfo(t *testing.T) {
	var buf bytes.Buffer
	logger := New(&Options{Output: &buf})
	logger.Debug("debug line")
	logger.Info("info line")

	out := buf.String()
	if strings.Contains(out, "debug line") {
		t.Errorf("log = %q, want debug suppressed at the default level", out)
	}
	if !strings.Contains(out, "info line") {
		t.Errorf("log = %q, want info present", out)
	}
}

func TestEnabledFollowsTheConfiguredLevel(t *testing.T) {
	var buf bytes.Buffer
	logger := New(&Options{Level: slog.LevelWarn, Output: &buf})
	if logger.Enabled(context.Background(), slog.LevelInfo) {
		t.Error("info reported enabled at warn level")
	}
	if !logger.Enabled(context.Background(), slog.LevelError) {
		t.Error("error reported disabled at warn level")
	}
}

func TestIsSensitive(t *testing.T) {
	for key, want := range map[string]bool{
		"authorization":   true,
		"Authorization":   true,
		"cookie":          true,
		"set-cookie":      true,
		"password":        true,
		"token":           true,
		"secret":          true,
		"api_key":         true,
		"apikey":          true,
		"bootstrap_token": true,
		"id_token":        true,
		"refresh_token":   true,
		"status":          false,
		"host":            false,
		"":                false,
		"authorization2":  false,
	} {
		if got := isSensitive(key); got != want {
			t.Errorf("isSensitive(%q) = %v, want %v", key, got, want)
		}
	}
}

// --- OBS-004: traceparent propagation ---

func TestTraceIDFromTraceparentAcceptsAValidHeader(t *testing.T) {
	const tp = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	got := TraceIDFromTraceparent(tp)
	if got != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Fatalf("TraceIDFromTraceparent = %q, want the trace-id", got)
	}
	if !strings.Contains(tp, got) {
		t.Fatal("the returned id is not part of the header it came from")
	}
}

func TestTraceIDFromTraceparentToleratesSurroundingSpace(t *testing.T) {
	if got := TraceIDFromTraceparent("  00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01\t"); got == "" {
		t.Fatal("a header with surrounding whitespace was rejected")
	}
}

func TestTraceIDFromTraceparentRejectsMalformedHeaders(t *testing.T) {
	// A traceparent the server cannot parse must not become the correlation
	// id: it would key the operator's logs by whatever the caller sent.
	for name, tp := range map[string]string{
		"empty":            "",
		"too few fields":   "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7",
		"too many fields":  "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01-extra",
		"short trace id":   "00-4bf92f35-00f067aa0ba902b7-01",
		"short parent id":  "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa-01",
		"short version":    "0-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		"short flags":      "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-1",
		"reserved version": "ff-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		"uppercase hex":    "00-4BF92F3577B34DA6A3CE929D0E0E4736-00f067aa0ba902b7-01",
		"non hex":          "00-zzz92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		"zero trace id":    "00-00000000000000000000000000000000-00f067aa0ba902b7-01",
		"zero parent id":   "00-4bf92f3577b34da6a3ce929d0e0e4736-0000000000000000-01",
	} {
		if got := TraceIDFromTraceparent(tp); got != "" {
			t.Errorf("%s: TraceIDFromTraceparent(%q) = %q, want it rejected", name, tp, got)
		}
	}
}

func TestIsLowerHex(t *testing.T) {
	for in, want := range map[string]bool{
		"00":     true,
		"abcdef": true,
		"0123":   true,
		"ABC":    false,
		"xyz":    false,
		"":       false,
		"0g":     false,
	} {
		if got := isLowerHex(in); got != want {
			t.Errorf("isLowerHex(%q) = %v, want %v", in, got, want)
		}
	}
}
