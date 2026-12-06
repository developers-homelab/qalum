package config

import (
	"errors"
	"net"
	"net/url"
	"strings"
	"unicode"
)

// ErrInvalidServerURL is returned for an address that is not a server's base
// URL: not http(s), no host, or carrying anything beyond scheme, host and port.
var ErrInvalidServerURL = errors.New("config: not a server address")

// DuplicateHostError is returned when a server with the same address is already
// saved under another name. Two names for one server would share a device key
// and a login, and removing one would silently break the other.
type DuplicateHostError struct{ Existing string }

func (e *DuplicateHostError) Error() string {
	return "config: that server is already saved as " + e.Existing
}

// ErrInvalidServerName is returned for a name that cannot be typed back: empty,
// or containing whitespace or control characters.
var ErrInvalidServerName = errors.New("config: not a usable server name")

// NormalizeServerURL renders a server address in the one form it is stored and
// compared in: `scheme://host[:port]`.
//
//   - a bare host is https, the way every deployment but a local one is;
//   - the scheme and host are lower case;
//   - the scheme's default port (443 for https, 80 for http) is dropped;
//   - there is no trailing slash, and no path, query, fragment or credentials --
//     those are refused rather than quietly discarded, because an address that
//     meant something by them would otherwise connect somewhere else.
//
// It is idempotent: normalizing its own output returns it unchanged.
func NormalizeServerURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", ErrInvalidServerURL
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", ErrInvalidServerURL
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", ErrInvalidServerURL
	}
	if u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		(u.Path != "" && u.Path != "/") {
		return "", ErrInvalidServerURL
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if port == "" {
		if strings.Contains(host, ":") { // an IPv6 literal keeps its brackets
			host = "[" + host + "]"
		}
		return scheme + "://" + host, nil
	}
	return scheme + "://" + net.JoinHostPort(host, port), nil
}

// ValidateServerName reports whether a name can be used for a saved server. A
// name may be a URL, so punctuation is allowed; what is not allowed is anything
// that cannot be typed back or told apart on the command line.
func ValidateServerName(name string) error {
	if name == "" || name != strings.TrimSpace(name) {
		return ErrInvalidServerName
	}
	for _, r := range name {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return ErrInvalidServerName
		}
	}
	return nil
}

// FindServer resolves what a user typed to a saved server: the exact name
// first, then an address that normalizes to the same server as a saved one.
// `https://a.example.com/`, `A.example.com` and `https://a.example.com:443`
// all find the server saved as `https://a.example.com`.
//
// An address that matches more than one saved server (a configuration from
// before duplicates were refused) finds none: guessing which one was meant is
// how a logout lands on the wrong credential. The names still work.
func (s *State) FindServer(arg string) (ServerEntry, bool) {
	if e, ok := s.Servers[arg]; ok {
		e.Name = arg
		return e, true
	}
	want, err := NormalizeServerURL(arg)
	if err != nil {
		return ServerEntry{}, false
	}
	var found ServerEntry
	n := 0
	for name, e := range s.Servers {
		if have, err := NormalizeServerURL(e.Host); err == nil && have == want {
			found, found.Name = e, name
			n++
		}
	}
	return found, n == 1
}

// serverWithHost reports the saved server, other than skip, whose address is
// host.
func (s *State) serverWithHost(host, skip string) (string, bool) {
	want, err := NormalizeServerURL(host)
	if err != nil {
		return "", false
	}
	for name, e := range s.Servers {
		if name == skip {
			continue
		}
		if have, err := NormalizeServerURL(e.Host); err == nil && have == want {
			return name, true
		}
	}
	return "", false
}

// CheckHostFree refuses an address another saved server already has.
func (s *State) CheckHostFree(host, skip string) error {
	if name, ok := s.serverWithHost(host, skip); ok {
		return &DuplicateHostError{Existing: name}
	}
	return nil
}
