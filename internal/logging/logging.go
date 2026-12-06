// Package logging provides a slog handler that carries a correlation ID
// (OBS-004) and redacts credential/authorization material from log lines
// (OBS-006).
package logging

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
)

// Options controls the handler.
type Options struct {
	Level      slog.Leveler
	RedactAuth bool // OBS-006: redact Authorization, Cookie, Set-Cookie values
	Output     io.Writer
}

type ctxKey struct{}

// WithCorrelation stores id in ctx; id is propagated by the handler into
// every log line as "request_id".
func WithCorrelation(ctx context.Context, id string) context.Context {
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, ctxKey{}, id)
}

// CorrelationFrom returns the correlation id stored in ctx, if any.
func CorrelationFrom(ctx context.Context) string {
	v, _ := ctx.Value(ctxKey{}).(string)
	return v
}

// NewCorrelationID returns a fresh random id (16 hex chars = 64 bits).
// OBS-004 requires this when no trusted traceparent is present.
func NewCorrelationID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// handler wraps a slog.Handler to inject request_id from context and redact
// sensitive values.
type handler struct {
	inner      slog.Handler
	redactAuth bool
}

func (h *handler) Enabled(ctx context.Context, lvl slog.Level) bool {
	return h.inner.Enabled(ctx, lvl)
}

func (h *handler) Handle(ctx context.Context, r slog.Record) error {
	// Build a new record so we can both redact sensitive attrs and add the
	// request_id from context in one pass. Sensitive values are replaced
	// with "<redacted>"; the key is preserved so operators can see that a
	// value existed.
	nr := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)
	r.Attrs(func(a slog.Attr) bool {
		if isSensitive(a.Key) && h.redactAuth {
			a.Value = slog.StringValue("<redacted>")
			redactedCount.Add(1)
		}
		nr.AddAttrs(a)
		return true
	})
	if id := CorrelationFrom(ctx); id != "" {
		nr.AddAttrs(slog.String("request_id", id))
	}
	return h.inner.Handle(ctx, nr)
}

func (h *handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &handler{inner: h.inner.WithAttrs(attrs), redactAuth: h.redactAuth}
}

func (h *handler) WithGroup(name string) slog.Handler {
	return &handler{inner: h.inner.WithGroup(name), redactAuth: h.redactAuth}
}

// New returns a *slog.Logger per opts, with correlation injection and
// credential redaction enabled when RedactAuth is true.
func New(opts *Options) *slog.Logger {
	out := opts.Output
	if out == nil {
		out = os.Stdout
	}
	level := opts.Level
	if level == nil {
		level = slog.LevelInfo
	}
	inner := slog.NewTextHandler(out, &slog.HandlerOptions{Level: level})
	h := &handler{inner: inner, redactAuth: opts.RedactAuth}
	return slog.New(h)
}

// isSensitive reports whether a key represents credential material that OBS-006
// forbids at default log levels. Keys are compared ASCII-case-insensitively.
func isSensitive(key string) bool {
	switch strings.ToLower(key) {
	case "authorization", "cookie", "set-cookie", "password", "token", "secret",
		"api_key", "apikey", "bootstrap_token", "id_token", "refresh_token":
		return true
	// OBS-006 names request bodies alongside credentials. A tunnelled
	// application's body routinely carries tokens in form fields and query
	// strings, and the body is not ours to inspect for which ones -- it is
	// the same data-protection liability AUD-007 keeps out of the audit store.
	case "body", "request_body", "response_body", "payload":
		return true
	}
	return false
}

// redactedCount is exposed for tests to assert redaction actually fired.
var redactedCount atomic.Int64

// CountRedacted returns the number of attrs replaced with <redacted> since
// process start. Test helper.
func CountRedacted() int64 { return redactedCount.Load() }

// TraceIDFromTraceparent returns the trace-id of a W3C traceparent header, or
// "" if the header is absent or malformed. OBS-004: when a trusted peer
// supplies a traceparent the server propagates its trace rather than minting
// an unrelated id, which would leave the tunnel as a gap in the trace.
//
// Format: version "-" trace-id "-" parent-id "-" flags, all lower-hex, with a
// 16-byte trace-id and an 8-byte parent-id. An all-zero trace-id is invalid.
func TraceIDFromTraceparent(traceparent string) string {
	parts := strings.Split(strings.TrimSpace(traceparent), "-")
	if len(parts) != 4 {
		return ""
	}
	version, traceID, parentID, flags := parts[0], parts[1], parts[2], parts[3]
	if len(version) != 2 || len(traceID) != 32 || len(parentID) != 16 || len(flags) != 2 {
		return ""
	}
	if version == "ff" {
		return "" // reserved as invalid by the spec
	}
	for _, p := range parts {
		if !isLowerHex(p) {
			return ""
		}
	}
	if strings.Trim(traceID, "0") == "" || strings.Trim(parentID, "0") == "" {
		return ""
	}
	return traceID
}

func isLowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return len(s) > 0
}
