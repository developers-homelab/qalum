package main

// The daemon API's shapes this plugin uses (docs/api/qalum-daemon.yaml,
// components/schemas). Only the fields read or sent here; the API adds fields
// without a new version, and decoding ignores the ones it does not know.

// Error codes the plugin words for itself or acts on (APIError.error_code).
const (
	codeAutoPortAmbiguous = "auto_port_ambiguous"
	codeNotLoggedIn       = "not_logged_in"
	codeNoCredential      = "no_credential"
	codeServerNotFound    = "server_not_found"
	codeAlreadyRunning    = "already_running"
	codeStackNotFound     = "stack_not_found"
	codeStackExists       = "stack_exists"
	codeStackInvalid      = "stack_invalid"
	codeStackFileNotFound = "stack_file_not_found"
	codeStackNameChanged  = "stack_name_changed"
	codeNoSuchTunnel      = "no_such_tunnel"
)

// apiError is APIError: every refusal the daemon answers.
type apiError struct {
	Status     int             `json:"-"`
	Message    string          `json:"error"`
	Code       string          `json:"error_code,omitempty"`
	ExitCode   int             `json:"exit_code"`
	Tunnel     *tunnelInfo     `json:"tunnel,omitempty"`
	Candidates []autoCandidate `json:"candidates,omitempty"`
	Connection string          `json:"connection,omitempty"`
	// Server, with not_logged_in from a stack's up: the server without a
	// device key, by the name and address to log in with (ST-006).
	Server *serverRequest `json:"server,omitempty"`
}

// serverRequest is ServerRequest: a server's name and address.
type serverRequest struct {
	Name string `json:"name,omitempty"`
	Host string `json:"host"`
}

func (e *apiError) Error() string { return e.Message }

// status is Status (`GET /info`); only what a plugin needs from it (ST-033).
type status struct {
	Language    string `json:"language,omitempty"`
	Interactive string `json:"interactive,omitempty"`
	Version     string `json:"version"`
}

// autoCandidate is AutoCandidate: a server found listening (CD-095).
type autoCandidate struct {
	Port    int    `json:"port"`
	Host    string `json:"host,omitempty"`
	PID     int    `json:"pid"`
	Process string `json:"process,omitempty"`
	Cwd     string `json:"cwd,omitempty"`
}

// tunnelInfo is TunnelInfo, the fields shown here.
type tunnelInfo struct {
	Name            string `json:"name"`
	Server          string `json:"server"`
	Public          string `json:"public,omitempty"`
	LocalHost       string `json:"local_host,omitempty"`
	Local           int    `json:"local"`
	State           string `json:"state"`
	Attempt         int    `json:"attempt,omitempty"`
	NextInMs        int    `json:"next_in_ms,omitempty"`
	Reason          string `json:"reason,omitempty"`
	Stack           string `json:"stack,omitempty"`
	StackConnection string `json:"stack_connection,omitempty"`
}

// stackRequest is StackRequest: `file` or `dir`, not both.
type stackRequest struct {
	File string `json:"file,omitempty"`
	Dir  string `json:"dir,omitempty"`
}

// stackInfo is StackInfo.
type stackInfo struct {
	Name          string            `json:"name"`
	File          string            `json:"file"`
	Dir           string            `json:"dir"`
	CurrentServer string            `json:"current_server,omitempty"`
	Error         string            `json:"error,omitempty"`
	Connections   []stackConnection `json:"connections"`
	Orphans       []tunnelInfo      `json:"orphans,omitempty"`
}

// stackConnection is StackConnection.
type stackConnection struct {
	Name       string      `json:"name"`
	TunnelName string      `json:"tunnel_name"`
	State      string      `json:"state"`
	Tunnel     *tunnelInfo `json:"tunnel,omitempty"`
}

// stackUpRequest is StackUpRequest. Detach is always sent: the API's default
// is detached, and compose's is attached (ST-022).
type stackUpRequest struct {
	Connections []string       `json:"connections,omitempty"`
	Profiles    []string       `json:"profiles,omitempty"`
	Server      string         `json:"server,omitempty"`
	Detach      bool           `json:"detach"`
	Pids        map[string]int `json:"pids,omitempty"`
}

// stackDownRequest is StackDownRequest.
type stackDownRequest struct {
	RemoveOrphans bool `json:"remove_orphans,omitempty"`
}

// stackMessage is StackMessage: one line of an attached `up`.
type stackMessage struct {
	Connection string      `json:"connection,omitempty"`
	Tunnel     *tunnelInfo `json:"tunnel,omitempty"`
	Log        *logLine    `json:"log,omitempty"`
	End        *stackEnd   `json:"end,omitempty"`
}

// stackEnd is StackEnd.
type stackEnd struct {
	Shutdown   bool   `json:"shutdown,omitempty"`
	Connection string `json:"connection,omitempty"`
	Error      string `json:"error,omitempty"`
	ExitCode   int    `json:"exit_code,omitempty"`
}

// logLine is LogLine.
type logLine struct {
	Name string `json:"name"`
	Ts   string `json:"ts"`
	Text string `json:"text"`
}

// loginRequest is LoginRequest.
type loginRequest struct {
	Server string `json:"server"`
	Name   string `json:"name,omitempty"`
	Lang   string `json:"lang,omitempty"`
}

// loginEvent is LoginEvent.
type loginEvent struct {
	Type             string `json:"type"`
	ID               string `json:"id,omitempty"`
	Stream           string `json:"stream,omitempty"`
	Text             string `json:"text,omitempty"`
	URL              string `json:"url,omitempty"`
	Fingerprint      string `json:"fingerprint,omitempty"`
	ExpiresInSeconds int    `json:"expires_in_seconds,omitempty"`
	Question         string `json:"question,omitempty"`
	Default          string `json:"default,omitempty"`
	Server           string `json:"server,omitempty"`
	Error            string `json:"error,omitempty"`
	ErrorCode        string `json:"error_code,omitempty"`
	ExitCode         int    `json:"exit_code,omitempty"`
}

// loginAnswer is LoginAnswer.
type loginAnswer struct {
	Answer string `json:"answer"`
}
