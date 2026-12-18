package daemon

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/developers-homelab/qalum/internal/cli/inspect"
)

// The daemon API is REST over the same owner-only IPC as before (CD-012):
// a named pipe on Windows, a 0600 Unix socket elsewhere. The model is the
// Docker Engine API -- versioned paths, an OpenAPI document as the one source
// (docs/api/qalum-daemon.yaml), and streams as chunked NDJSON.
//
// It used to be newline-delimited JSON with an "op" field, justified by CLI
// and daemon being one binary: there was no second implementation to keep in
// step. There is now -- the desktop app and plugins are separate clients
// written against the document -- so the protocol has a version and a
// specification, and the CLI is just the first client.

// APIHost is the only Host a request may name. The transport is a pipe or a
// socket, so the name is never resolved; it is checked so that a request
// relayed from somewhere it should not come from -- a browser that reached a
// forwarded socket, say -- is refused rather than served.
const APIHost = "qalum-daemon"

// APIVersion is the newest API this daemon speaks and MinAPIVersion the
// oldest. Adding a field does not change the version; removing one or changing
// what one means does (§3.2 of the plan, the same rule Docker states).
const (
	APIVersion    = "1.2"
	MinAPIVersion = "1.0"
)

// Headers `GET /_ping` answers with, so a client can choose a version before
// it sends anything that depends on one.
const (
	HeaderAPIVersion    = "API-Version"
	HeaderMinAPIVersion = "Min-API-Version"
)

// What keeps a daemon from counting down to its idle shutdown (CD-013): live
// tunnels, Remote being on for a server (RM-051: it stands by with no tunnel
// at all), or clients following events.
const (
	IdlePausedTunnels     = "tunnels"
	IdlePausedRemote      = "remote"
	IdlePausedSubscribers = "subscribers"
	// IdlePausedDisabled: the daemon was started with --no-idle-shutdown, as
	// the boot entry starts it (CD-122, D5), and never counts down.
	IdlePausedDisabled = "disabled"
)

// VersionInfo answers `GET /version`.
type VersionInfo struct {
	APIVersion    string `json:"api_version"`
	MinAPIVersion string `json:"min_api_version"`
	// Version is the daemon's build, as `daemon status` shows it.
	Version string `json:"version"`
	OS      string `json:"os"`
	Arch    string `json:"arch"`
}

// APIError is the body of every error response. The three fields keep the
// meaning the line protocol gave them: Message is the daemon's own English
// sentence, Code names a refusal a client words for itself in the user's
// language, and ExitCode is the CD-036 code a CLI exits with.
//
// Some refusals carry the object they are about, so a client can say more
// than the sentence does: the tunnel that is already running or did not come
// up, the replayed exchange the application did not answer, the inspector
// port that is taken.
type APIError struct {
	StatusCode int               `json:"-"`
	Message    string            `json:"error"`
	Code       string            `json:"error_code,omitempty"`
	ExitCode   int               `json:"exit_code"`
	Tunnel     *TunnelInfo       `json:"tunnel,omitempty"`
	Exchange   *inspect.Exchange `json:"exchange,omitempty"`
	Web        *WebInfo          `json:"web,omitempty"`
	// Candidates, with ErrorAutoPortAmbiguous, are the servers an automatic
	// port found (CD-095): the client chooses one and asks again with its pid.
	Candidates []AutoCandidate `json:"candidates,omitempty"`
	// Connection, for a stack, is the connection the error is about.
	Connection string `json:"connection,omitempty"`
	// Server, with ErrorNotLoggedIn from a stack's up, is the server without
	// a device key, by the name and address to log in with (ST-006).
	Server *ServerRequest `json:"server,omitempty"`
}

func (e *APIError) Error() string { return e.Message }

// Error codes the API adds to the ones the line protocol had (ipc.go).
const (
	// ErrorNotConnected: POST /tunnels settled on something other than a
	// connected tunnel -- a terminal failure, or a retry in progress. Tunnel
	// says which.
	ErrorNotConnected = "not_connected"
	// ErrorBadRequest: the request could not be read, or misses something it
	// needs.
	ErrorBadRequest = "bad_request"
	// ErrorAPIVersion: the path names a version this daemon does not speak.
	ErrorAPIVersion = "api_version_unsupported"
	// ErrorForbidden: the Host or Origin check refused the request.
	ErrorForbidden = "forbidden"
	// ErrorNotFound: no such route.
	ErrorNotFound = "not_found"
)

// ConnectMessage is one line of an attached `POST /tunnels` stream. The first
// line carries Tunnel; Log lines follow for as long as the client stays; End
// is the last line when the daemon, not the client, ends the stream.
type ConnectMessage struct {
	Tunnel *TunnelInfo `json:"tunnel,omitempty"`
	Log    *LogLine    `json:"log,omitempty"`
	End    *ConnectEnd `json:"end,omitempty"`
}

// ConnectEnd says why an attached stream ended: Shutdown when the daemon
// stopped, otherwise the tunnel ended underneath the client and Tunnel, Error
// and ExitCode say how. Restarting, with Shutdown, is a `daemon restart`
// (CD-130): a new daemon is coming, and the client opens its tunnel again on it.
type ConnectEnd struct {
	Shutdown   bool        `json:"shutdown,omitempty"`
	Restarting bool        `json:"restarting,omitempty"`
	Tunnel     *TunnelInfo `json:"tunnel,omitempty"`
	Error      string      `json:"error,omitempty"`
	ExitCode   int         `json:"exit_code,omitempty"`
}

// ExchangeList answers `GET /tunnels/{name}/exchanges`: the listing, or with
// full=true every exchange with its payloads, and how full the record is.
type ExchangeList struct {
	Summaries []inspect.Summary  `json:"summaries,omitempty"`
	Exchanges []inspect.Exchange `json:"exchanges,omitempty"`
	Stats     inspect.Stats      `json:"stats"`
}

// ExchangeMessage is one line of `GET /tunnels/{name}/exchanges?follow=true`:
// the listing first, one Summary per line, then a Stats line that marks where
// the history ends, then an Event per change.
type ExchangeMessage struct {
	Summary *inspect.Summary `json:"summary,omitempty"`
	Stats   *inspect.Stats   `json:"stats,omitempty"`
	Event   *inspect.Event   `json:"event,omitempty"`
}

// ExchangeDetail answers `GET /tunnels/{name}/exchanges/{id}`.
type ExchangeDetail struct {
	Exchange inspect.Exchange `json:"exchange"`
	Stats    inspect.Stats    `json:"stats"`
}

// RecordingRequest is the body of `PUT /tunnels/{name}/recording`.
type RecordingRequest struct {
	Enabled bool `json:"enabled"`
}

// InspectorSessionRequest is the body of `POST /inspector/sessions`.
type InspectorSessionRequest struct {
	// Port is where to start the page if it is not running yet; 0 is the
	// default.
	Port int `json:"port,omitempty"`
	// Lang is the language the page speaks.
	Lang string `json:"lang,omitempty"`
}

// apiVersion is a parsed "major.minor".
type apiVersion struct{ major, minor int }

func parseAPIVersion(s string) (apiVersion, bool) {
	maj, min, ok := strings.Cut(s, ".")
	if !ok {
		return apiVersion{}, false
	}
	a, err1 := strconv.Atoi(maj)
	b, err2 := strconv.Atoi(min)
	if err1 != nil || err2 != nil || a < 0 || b < 0 {
		return apiVersion{}, false
	}
	return apiVersion{a, b}, true
}

func (v apiVersion) less(o apiVersion) bool {
	if v.major != o.major {
		return v.major < o.major
	}
	return v.minor < o.minor
}

func (v apiVersion) String() string { return fmt.Sprintf("%d.%d", v.major, v.minor) }

func mustAPIVersion(s string) apiVersion {
	v, ok := parseAPIVersion(s)
	if !ok {
		panic("bad API version constant " + s)
	}
	return v
}

// negotiate picks the newest version both ranges hold, or reports that they
// do not overlap.
func negotiate(clientMin, clientMax, daemonMin, daemonMax apiVersion) (apiVersion, bool) {
	chosen := clientMax
	if daemonMax.less(chosen) {
		chosen = daemonMax
	}
	floor := clientMin
	if floor.less(daemonMin) {
		floor = daemonMin
	}
	if chosen.less(floor) {
		return apiVersion{}, false
	}
	return chosen, true
}
