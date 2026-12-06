package config

import "strconv"

// validate.go is what a saved connection's settings must be, checked the same
// way whoever saves one: `config connection add|modify` in the CLI, and the
// daemon API's `POST|PUT /connections` (D2). The CLI words each refusal in the
// user's language; the API names it in its error body.

// Defaults a saved connection takes for what it was not given: the CLI's
// `config connection add` flags default to them (and the service host to
// upstream.DefaultHost), and the daemon API applies
// them to an empty field.
const (
	DefaultServiceProtocol = "http"
	DefaultServiceSNI      = "localhost"
)

// ConnectionError is a connection setting that is not one.
type ConnectionError struct {
	// Kind is one of the Conn* constants below.
	Kind  string
	Value string
}

// ConnectionError kinds.
const (
	// ConnBadRestart: a restart policy that is not one of RestartNo,
	// RestartAlways, RestartUnlessStopped.
	ConnBadRestart = "bad-restart"
	// ConnRestartLocal: a restart policy in a local config, which the daemon
	// never reads (CD-121).
	ConnRestartLocal = "restart-local"
	// ConnInspectNegative: a negative inspect limit (CD-102).
	ConnInspectNegative = "inspect-negative"
	// ConnBadPort: a fixed service port outside 1-65535.
	ConnBadPort = "bad-port"
	// ConnBadProtocol: a service protocol that is neither http nor https.
	ConnBadProtocol = "bad-protocol"
	// ConnBadRandomFallback: a random fallback that is neither accept nor
	// reject (CD-009).
	ConnBadRandomFallback = "bad-random-fallback"
)

func (e *ConnectionError) Error() string {
	switch e.Kind {
	case ConnBadRestart:
		return "restart must be no, always or unless-stopped, not " + quote(e.Value)
	case ConnRestartLocal:
		return "a restart policy is read only from the user config"
	case ConnInspectNegative:
		return "inspect limits cannot be negative"
	case ConnBadPort:
		return "the service port must be 1-65535, not " + e.Value
	case ConnBadProtocol:
		return "the service protocol must be http or https, not " + quote(e.Value)
	case ConnBadRandomFallback:
		return "the random fallback must be accept or reject, not " + quote(e.Value)
	}
	return "config: connection: " + e.Kind + " " + e.Value
}

func quote(s string) string { return `"` + s + `"` }

// CheckRestart refuses a restart policy that is not one, and one for a local
// config (local): the daemon reads only the user config (CD-121), and a policy
// it never sees would be a setting that does nothing.
func CheckRestart(restart string, local bool) error {
	if !ValidRestart(restart) {
		return &ConnectionError{Kind: ConnBadRestart, Value: restart}
	}
	if local && restart != "" && restart != RestartNo {
		return &ConnectionError{Kind: ConnRestartLocal, Value: restart}
	}
	return nil
}

// CheckInspectLimits refuses a negative limit; 0 is the default (CD-102).
func CheckInspectLimits(maxEntries, maxMB int) error {
	if maxEntries < 0 || maxMB < 0 {
		return &ConnectionError{Kind: ConnInspectNegative}
	}
	return nil
}

// CheckServicePort refuses a fixed port no service can listen on.
func CheckServicePort(port int) error {
	if port < 1 || port > 65535 {
		return &ConnectionError{Kind: ConnBadPort, Value: strconv.Itoa(port)}
	}
	return nil
}

// CheckServiceProtocol refuses a protocol a tunnel cannot speak to its
// service; empty is DefaultServiceProtocol.
func CheckServiceProtocol(p string) error {
	switch p {
	case "", "http", "https":
		return nil
	}
	return &ConnectionError{Kind: ConnBadProtocol, Value: p}
}

// CheckConnection is every check a connection saved to a config takes: its
// restart policy, inspect limits, port, protocol and automatic port (AutoFor,
// whose refusal is an *AutoError). root is the local config's root, empty for
// the user config.
func CheckConnection(e ConnectionEntry, root string) error {
	if err := CheckRestart(e.Restart, root != ""); err != nil {
		return err
	}
	if err := CheckInspectLimits(e.InspectMaxEntries, e.InspectMaxMB); err != nil {
		return err
	}
	if !e.ServiceAuto {
		if err := CheckServicePort(e.ServicePort); err != nil {
			return err
		}
	}
	if err := CheckServiceProtocol(e.ServiceProtocol); err != nil {
		return err
	}
	e.LocalRoot = root
	_, _, err := e.AutoFor()
	return err
}
