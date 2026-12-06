package logging

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
)

func TestCorrelationPropagatedIntoLogLine(t *testing.T) {
	// OBS-004: correlation id present in every log line.
	var buf bytes.Buffer
	l := New(&Options{Level: slog.LevelInfo, Output: &buf})
	ctx := WithCorrelation(context.Background(), "req-abc")
	l.InfoContext(ctx, "hello")
	out := buf.String()
	if !strings.Contains(out, "request_id=req-abc") {
		t.Fatalf("missing request_id in line:\n%s", out)
	}
}

func TestRedactionHidesAuthorizationAndCookie(t *testing.T) {
	// OBS-006: credentials redacted at default level.
	var buf bytes.Buffer
	l := New(&Options{Level: slog.LevelInfo, RedactAuth: true, Output: &buf})
	before := CountRedacted()
	l.Info("sent request",
		slog.String("authorization", "Bearer super-secret"),
		slog.String("cookie", "session=xyz"))
	out := buf.String()
	if strings.Contains(out, "super-secret") {
		t.Fatalf("auth value leaked:\n%s", out)
	}
	if strings.Contains(out, "session=xyz") {
		t.Fatalf("cookie value leaked:\n%s", out)
	}
	if got := CountRedacted() - before; got < 2 {
		t.Fatalf("expected at least 2 redactions, got %d", got)
	}
	if !strings.Contains(out, "<redacted>") {
		t.Fatalf("expected <redacted> marker:\n%s", out)
	}
}

func TestRedactDoesNotFireWhenDisabled(t *testing.T) {
	var buf bytes.Buffer
	l := New(&Options{Level: slog.LevelInfo, RedactAuth: false, Output: &buf})
	l.Error("ctx", slog.String("token", "tok123"))
	if !strings.Contains(buf.String(), "tok123") {
		t.Fatal("token redacted while RedactAuth=false")
	}
}

func TestNewCorrelationIDIsUniqueAndHex(t *testing.T) {
	a, b := NewCorrelationID(), NewCorrelationID()
	if a == "" || b == "" || a == b {
		t.Fatalf("ids not unique/hex: %q %q", a, b)
	}
	for _, r := range a {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			t.Fatalf("non-hex char in id %q", a)
		}
	}
}
