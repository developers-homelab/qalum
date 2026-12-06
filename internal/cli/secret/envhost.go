package secret

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
)

// envhost.go implements AUTH-092..AUTH-095: `QALUM_TOKEN` names an API key,
// and it is only usable together with `QALUM_HOST`, which says which server
// that key belongs to.
//
// The defect it fixes was measured: with three servers configured and one
// token exported, all three claimed to hold a credential, and one of them
// received the whole token on the wire. Exporting a development credential for
// CI and then connecting to production by hand was enough to send it there.

// EnvHostVar and EnvTokenVar are the pair.
const (
	EnvHostVar  = "QALUM_HOST"
	EnvTokenVar = "QALUM_TOKEN"
)

// ErrTokenWithoutHost is returned when QALUM_TOKEN is set and QALUM_HOST
// is not (AUTH-093).
//
// It is an error rather than a silent fallback to the current server, because
// that fallback is the defect: it sends the credential to a server the user did
// not name. Treating it as "no token set" would be just as bad in the other
// direction -- CI would lose its credential with nothing to explain why.
var ErrTokenWithoutHost = errors.New(
	EnvTokenVar + " is set but " + EnvHostVar + " is not; set " + EnvHostVar +
		" to the server this credential belongs to")

// ErrTokenForAnotherHost is returned when both are set and the request is for
// a different server.
var ErrTokenForAnotherHost = errors.New("the credential in " + EnvTokenVar + " belongs to another server")

// EnvToken reads QALUM_TOKEN for one server at a time (AUTH-092).
//
// Its Get takes the server because an earlier reader ignored it and handed the
// same token to every server that asked.
type EnvToken struct {
	// Getenv is injectable for tests. Nil uses os.Getenv.
	Getenv func(string) string
	// HostOf resolves a configured server name to its host, because commands
	// ask about the name a user gave a server while QALUM_HOST is an
	// address.
	//
	// Nil treats the key as an address already, which is what a caller with no
	// configuration to consult has: `QALUM_HOST` names a server that need
	// not appear in any file (AUTH-094).
	HostOf func(server string) (string, bool)
}

func (b EnvToken) getenv(k string) string {
	if b.Getenv != nil {
		return b.Getenv(k)
	}
	return os.Getenv(k)
}

// Get returns the token only when QALUM_HOST names the server being asked
// about. A token without QALUM_HOST is an error, not an absence: AUTH-093
// wants the missing variable named rather than the token treated as unset.
func (b EnvToken) Get(server string) (string, error) {
	token := b.getenv(EnvTokenVar)
	if token == "" {
		return "", ErrNoToken
	}
	host := strings.TrimSpace(b.getenv(EnvHostVar))
	if host == "" {
		return "", ErrTokenWithoutHost
	}
	// AUTH-094: the comparison is on normalised hosts, and QALUM_HOST does
	// not have to appear in the configuration file -- a CI runner naming a
	// server it never stored a profile for is the ordinary case.
	target := server
	if b.HostOf != nil {
		if resolved, ok := b.HostOf(server); ok {
			target = resolved
		}
	}
	if !SameHost(host, target) {
		return "", fmt.Errorf("%w (%s names %s, this is %s)", ErrTokenForAnotherHost, EnvHostVar, host, target)
	}
	return token, nil
}

// Host returns the value of QALUM_HOST, which AUTH-095 also makes the
// current server: an environment variable overriding stored state is the
// general rule, and it is the only thing that makes CI deterministic.
func (b EnvToken) Host() string { return strings.TrimSpace(b.getenv(EnvHostVar)) }

// SameHost compares two server addresses after normalisation (AUTH-094):
// trailing slashes removed, host lowercased, and the scheme's default port
// filled in so that `https://a.example.com` and `https://A.example.com:443/`
// are the same server.
func SameHost(a, b string) bool {
	na, oka := NormalizeHost(a)
	nb, okb := NormalizeHost(b)
	if !oka || !okb {
		// Fall back to a plain comparison rather than declaring a match: an
		// address neither side could parse must not be treated as equal to
		// anything.
		return oka == okb && strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
	}
	return na == nb
}

// NormalizeHost renders an address in the one form comparisons use.
func NormalizeHost(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	if !strings.Contains(raw, "://") {
		// A bare host is https, which is what every non-development
		// deployment is, and what the CLI writes into a profile.
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port == "" {
		switch scheme {
		case "https":
			port = "443"
		case "http":
			port = "80"
		default:
			return "", false
		}
	}
	return scheme + "://" + net.JoinHostPort(host, port), true
}
