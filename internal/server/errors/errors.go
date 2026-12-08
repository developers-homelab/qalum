// Package errors implements the ERR-001~006 failure-mapping and error-document
// requirements (S4). Error responses are content-negotiated (ERR-005), carry
// the correlation ID (ERR-003), redact internal details (ERR-004), and cover
// the full status mapping (ERR-001).
package errors

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"

	"github.com/developers-homelab/qalum/internal/logging"
)

// ErrorCode identifies the failure category for machine pTryparsable dispatch.
type ErrorCode string

const (
	CodeNotFound        ErrorCode = "not_found"
	CodeTunnelDown      ErrorCode = "tunnel_unavailable"
	CodeBadGateway      ErrorCode = "bad_gateway"
	CodeGatewayTimeout  ErrorCode = "gateway_timeout"
	CodeTooLarge        ErrorCode = "request_too_large"
	CodeRequestTimeout  ErrorCode = "request_timeout"
	CodeHeadersTooLarge ErrorCode = "headers_too_large"
	CodeRateLimited     ErrorCode = "rate_limited"
	CodeForbidden       ErrorCode = "forbidden"
	CodeDraining        ErrorCode = "draining"
	CodeInternal        ErrorCode = "internal_error"

	// Codes for the v0.2 management API (CN-073). They share this vocabulary
	// rather than starting a second one, so a client parses one error shape
	// across the whole server.
	CodeUnauthorized ErrorCode = "unauthorized"
	CodeBadRequest   ErrorCode = "bad_request"
	CodeConflict     ErrorCode = "conflict"
	// CodeUnavailable is a dependency the server needs to answer -- the
	// cache holding login state -- not answering. It is the server's
	// failure: the caller's request and credentials may be fine.
	CodeUnavailable ErrorCode = "unavailable"
)

// ErrorDoc is the structured error document (ERR-005: JSON form includes at
// minimum error, code, and request_id fields).
type ErrorDoc struct {
	Error     ErrorCode `json:"error"`
	Status    int       `json:"code"`
	RequestID string    `json:"request_id,omitempty"`
	Message   string    `json:"message,omitempty"`
}

// Write sends a content-negotiated error document to the client (ERR-005:
// application/json when the request prefers JSON, text/html otherwise).
// It sets the X-Qalum-Request-Id header (ERR-003) and redacts internal
// details (ERR-004).
func Write(w http.ResponseWriter, r *http.Request, status int, code ErrorCode, msg string) {
	correlationID := logging.CorrelationFrom(r.Context())

	// ERR-003: correlation ID in header and body.
	w.Header().Set("X-Qalum-Request-Id", correlationID)

	// ERR-005: content negotiation.
	if prefersJSON(r) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		doc := ErrorDoc{
			Error:     code,
			Status:    status,
			RequestID: correlationID,
			Message:   redact(msg, code),
		}
		json.NewEncoder(w).Encode(doc)
		return
	}

	// text/html fallback (minimal, ERR-004: no internal details).
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	doc := ErrorDoc{
		Error:     code,
		Status:    status,
		RequestID: correlationID,
		Message:   redact(msg, code),
	}
	writeHTML(w, doc)
}

// WriteJSON writes the same error document as Write but never negotiates down
// to HTML. The management API owns whole path prefixes (CN-073): a JSON client
// that mistypes a path, or sends an Accept header a browser chose for it, must
// get a parsable error rather than a page.
func WriteJSON(w http.ResponseWriter, r *http.Request, status int, code ErrorCode, msg string) {
	correlationID := logging.CorrelationFrom(r.Context())
	w.Header().Set("X-Qalum-Request-Id", correlationID)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(ErrorDoc{
		Error:     code,
		Status:    status,
		RequestID: correlationID,
		Message:   redact(msg, code),
	})
}

// WriteWithRetry adds a Retry-After header before writing the error (503, 429).
func WriteWithRetry(w http.ResponseWriter, r *http.Request, status int, code ErrorCode, msg string, retryAfter string) {
	if retryAfter != "" {
		w.Header().Set("Retry-After", retryAfter)
	}
	Write(w, r, status, code, msg)
}

// WriteJSONWithRetry adds a Retry-After header and always writes JSON (CN-073).
func WriteJSONWithRetry(w http.ResponseWriter, r *http.Request, status int, code ErrorCode, msg string, retryAfter string) {
	if retryAfter != "" {
		w.Header().Set("Retry-After", retryAfter)
	}
	WriteJSON(w, r, status, code, msg)
}

// WriteDraining writes a 503 draining error with Connection: close (ERR-001
// "Server shutting down, draining" row).
func WriteDraining(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Connection", "close")
	WriteWithRetry(w, r, http.StatusServiceUnavailable, CodeDraining, "server is shutting down", "10")
}

// redact strips internal details from error messages (ERR-004). Internal
// addresses, client IPs, and other tenant identifiers are not exposed.
func redact(msg string, code ErrorCode) string {
	if msg == "" {
		switch code {
		case CodeNotFound:
			return "not found"
		case CodeTunnelDown:
			return "tunnel temporarily unavailable"
		case CodeBadGateway:
			return "upstream connection failed"
		case CodeGatewayTimeout:
			return "upstream did not respond in time"
		case CodeTooLarge:
			return "request body exceeds the configured limit"
		case CodeRequestTimeout:
			return "request body not received in time"
		case CodeHeadersTooLarge:
			return "request headers exceed the configured limit"
		case CodeRateLimited:
			return "rate limit exceeded"
		case CodeForbidden:
			return "access denied by policy"
		case CodeDraining:
			return "server is shutting down"
		case CodeUnauthorized:
			// Deliberately one message for every way authentication can fail
			// (ID-022, CN-019): which half was wrong is not the caller's to
			// learn.
			return "authentication required"
		case CodeBadRequest:
			return "the request could not be understood"
		case CodeConflict:
			return "the request conflicts with the current state"
		case CodeUnavailable:
			return "the server cannot reach a service it needs; try again shortly"
		default:
			return "internal error"
		}
	}
	// ERR-004: do not disclose internal listener addresses, client IPs, etc.
	// For now we preserve the message but strip any IP-like patterns.
	return stripInternalDetails(msg)
}

// prefersJSON checks if the request accepts or prefers JSON (ERR-005).
func prefersJSON(r *http.Request) bool {
	accept := r.Header.Get("Accept")
	if accept == "" {
		return true // default to JSON for API clients
	}
	return strings.Contains(accept, "application/json") ||
		strings.Contains(accept, "application/*") ||
		strings.Contains(accept, "*/*")
}

// addressish matches the shapes an internal address takes in a Go network
// error: a dotted-quad or bracketed IPv6 literal, optionally with a port, and
// a bare :port left behind once the host is removed.
var addressish = regexp.MustCompile(
	`\[[0-9a-fA-F:]+\](?::\d{1,5})?` + // [::1]:8080
		`|\b\d{1,3}(?:\.\d{1,3}){3}(?::\d{1,5})?` + // 127.0.0.1:8080
		`|(?::\d{2,5})\b`) // a stranded :8080

// stripInternalDetails removes internal addressing from an error message
// before it reaches the caller (ERR-004). Callers on the request path should
// pass an empty message and log the cause instead; this is the backstop for
// the ones that pass a wrapped error through by mistake, since a leaked
// listener address maps the operator's private network for free.
func stripInternalDetails(msg string) string {
	return addressish.ReplaceAllString(msg, "[redacted]")
}

// writeHTML writes a minimal HTML error document.
func writeHTML(w http.ResponseWriter, doc ErrorDoc) {
	// Escape essential values to prevent injection (ERR-004: no internal details).
	msg := strings.ReplaceAll(doc.Message, "<", "&lt;")
	msg = strings.ReplaceAll(msg, ">", "&gt;")
	_, _ = w.Write([]byte(`<!DOCTYPE html>
<html lang="en">
<head><meta charset="utf-8"><title>QALUM — ` + string(doc.Error) + `</title></head>
<body>
<h1>Error ` + http.StatusText(doc.Status) + `</h1>
<p>` + msg + `</p>
<p>Request ID: <code>` + doc.RequestID + `</code></p>
</body>
</html>
`))
}
