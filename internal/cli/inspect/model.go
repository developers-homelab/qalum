// Package inspect records the requests a tunnel forwards, so a developer can
// look at what arrived and send it to the application again (CD-100..CD-109).
//
// Everything here stays on the developer's machine: the daemon keeps the
// records in memory, nothing is written to disk, and nothing goes to the
// server. A tunnel that does not have inspection turned on records nothing
// and pays nothing on its forward path (CD-100).
package inspect

import (
	"encoding/base64"
	"encoding/json"
	"time"
	"unicode/utf8"
)

// Outcome is how an exchange ended.
type Outcome string

const (
	// OutcomeInFlight is an exchange the application is still answering.
	OutcomeInFlight Outcome = "in_flight"
	// OutcomeOK is a response relayed in full.
	OutcomeOK Outcome = "ok"
	// OutcomeUpstreamError is a 502: the application could not be reached,
	// or its answer could not be read.
	OutcomeUpstreamError Outcome = "upstream_error"
	// OutcomeUnavailable is a 503 from an automatic port with no server to
	// forward to (CD-098).
	OutcomeUnavailable Outcome = "unavailable"
	// OutcomeCancelled is a request the server stopped serving: its caller
	// went away, or the response ran past a limit.
	OutcomeCancelled Outcome = "cancelled"
	// OutcomeAborted is a body that broke off part way, in either direction.
	OutcomeAborted Outcome = "aborted"
	// OutcomeUpgraded is a 101: the connection became another protocol.
	OutcomeUpgraded Outcome = "upgraded"
)

// Done reports whether the exchange has ended.
func (o Outcome) Done() bool { return o != OutcomeInFlight && o != "" }

// Body is one direction's payload as far as it was kept.
type Body struct {
	// Data is the first BodyLimit bytes, exactly as they crossed the tunnel
	// (still compressed, if the application compressed them).
	Data []byte
	// Size is how many bytes there were in all, kept or not.
	Size int64
	// Truncated is set when Size is more than len(Data).
	Truncated bool
}

// bodyJSON is Body on the wire: text as text, anything else as base64, so a
// JSON consumer never has to guess.
type bodyJSON struct {
	Size      int64  `json:"size"`
	Truncated bool   `json:"truncated,omitempty"`
	Encoding  string `json:"encoding,omitempty"` // utf8 | base64
	Data      string `json:"data,omitempty"`
}

// MarshalJSON writes the body as UTF-8 text when it is, and base64 otherwise.
func (b Body) MarshalJSON() ([]byte, error) {
	out := bodyJSON{Size: b.Size, Truncated: b.Truncated}
	if len(b.Data) > 0 {
		if utf8.Valid(b.Data) {
			out.Encoding, out.Data = "utf8", string(b.Data)
		} else {
			out.Encoding, out.Data = "base64", base64.StdEncoding.EncodeToString(b.Data)
		}
	}
	return json.Marshal(out)
}

// UnmarshalJSON reads what MarshalJSON wrote.
func (b *Body) UnmarshalJSON(p []byte) error {
	var in bodyJSON
	if err := json.Unmarshal(p, &in); err != nil {
		return err
	}
	b.Size, b.Truncated, b.Data = in.Size, in.Truncated, nil
	switch in.Encoding {
	case "base64":
		d, err := base64.StdEncoding.DecodeString(in.Data)
		if err != nil {
			return err
		}
		b.Data = d
	case "utf8", "":
		if in.Data != "" {
			b.Data = []byte(in.Data)
		}
	}
	return nil
}

// Exchange is one request and what became of it.
type Exchange struct {
	ID int64 `json:"id"`
	// ReplayOf is the exchange this one re-sent, or 0.
	ReplayOf int64     `json:"replay_of,omitempty"`
	Start    time.Time `json:"start"`
	// DurationMs is how long the exchange took, or has taken so far.
	DurationMs int64   `json:"duration_ms"`
	Outcome    Outcome `json:"outcome"`
	// Error says what went wrong, in the daemon's words, for an exchange
	// that did not end OK.
	Error  string `json:"error,omitempty"`
	Method string `json:"method"`
	Path   string `json:"path"`
	Query  string `json:"query,omitempty"`
	// Remote is the caller's address as the server reported it, empty for a
	// replay.
	Remote string `json:"remote,omitempty"`
	// Target is the application address the request went to.
	Target        string              `json:"target,omitempty"`
	RequestHeader map[string][]string `json:"request_header"`
	RequestBody   Body                `json:"request_body"`
	Status        int                 `json:"status,omitempty"`
	// ResponseHeader is what the application sent; SentHeader is what went
	// to the caller after CD-003 rewrote it. SentHeader is left out when the
	// two are the same, and for a replay, which is not rewritten.
	ResponseHeader map[string][]string `json:"response_header,omitempty"`
	SentHeader     map[string][]string `json:"sent_header,omitempty"`
	ResponseBody   Body                `json:"response_body"`
	// WebSocket is the conversation after a 101, for an upgrade.
	WebSocket *WebSocket `json:"websocket,omitempty"`
}

// Summary is an exchange without its payloads, for a listing.
type Summary struct {
	ID         int64     `json:"id"`
	ReplayOf   int64     `json:"replay_of,omitempty"`
	Start      time.Time `json:"start"`
	DurationMs int64     `json:"duration_ms"`
	Outcome    Outcome   `json:"outcome"`
	Method     string    `json:"method"`
	Path       string    `json:"path"`
	Query      string    `json:"query,omitempty"`
	Status     int       `json:"status,omitempty"`
	// Size is the response body's size, which is what a listing shows.
	Size     int64 `json:"size"`
	Messages int   `json:"messages,omitempty"`
}

// Summary describes e for a listing.
func (e Exchange) Summary() Summary {
	s := Summary{
		ID: e.ID, ReplayOf: e.ReplayOf, Start: e.Start, DurationMs: e.DurationMs,
		Outcome: e.Outcome, Method: e.Method, Path: e.Path, Query: e.Query,
		Status: e.Status, Size: e.ResponseBody.Size,
	}
	if e.WebSocket != nil {
		s.Messages = e.WebSocket.Total
		s.Size = e.WebSocket.BytesIn + e.WebSocket.BytesOut
	}
	return s
}

// Replayable reports whether e can be sent again exactly as it arrived, and
// why not when it cannot.
func (e Exchange) Replayable() (ok bool, reason string) {
	switch {
	case e.RequestBody.Truncated:
		return false, "body_truncated"
	case e.WebSocket != nil || e.Outcome == OutcomeUpgraded:
		return false, "upgrade"
	}
	return true, ""
}

// WebSocket is what crossed an upgraded connection.
type WebSocket struct {
	// Protocol is "websocket", or the Upgrade header of anything else, whose
	// bytes are counted but not read.
	Protocol string `json:"protocol"`
	// BytesIn went from the caller to the application, BytesOut back.
	BytesIn  int64 `json:"bytes_in"`
	BytesOut int64 `json:"bytes_out"`
	// Messages are the most recent ones kept; Total counts every one seen,
	// and Dropped those no longer kept.
	Messages []Message `json:"messages,omitempty"`
	Total    int       `json:"total"`
	Dropped  int       `json:"dropped,omitempty"`
	// CloseCode is the status in the first close frame, 0 when none came.
	CloseCode   int    `json:"close_code,omitempty"`
	CloseReason string `json:"close_reason,omitempty"`
	// ParseError is set when the conversation stopped making sense as
	// WebSocket frames; recording stopped there, the relay did not.
	ParseError string `json:"parse_error,omitempty"`
}

// Message is one WebSocket message, reassembled from its frames.
type Message struct {
	At time.Time `json:"at"`
	// FromClient is true for the caller's messages, false for the
	// application's.
	FromClient bool `json:"from_client"`
	// Type is text, binary, close, ping or pong.
	Type string `json:"type"`
	// Data is the payload, decompressed when permessage-deflate was in use.
	Data Body `json:"data"`
	// Compressed is set when the message was sent compressed.
	Compressed bool `json:"compressed,omitempty"`
	// StillCompressed is set when a compressed message could not be
	// decompressed -- it was cut off, or an earlier one was -- so Data holds
	// the compressed bytes.
	StillCompressed bool `json:"still_compressed,omitempty"`
}
