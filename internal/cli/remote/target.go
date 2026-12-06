package remote

import (
	"context"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/upstream"
)

// target.go is where a connection's tunnel forwards to, and the destinations
// a remote command may never reach (RM-052).
//
// The judgement is made on resolved addresses, never on the name, for the
// reason CD-026 gives: a name can resolve to anything, and the address is what
// is connected to.

// LookupIP resolves a host name. A variable so a test can say what DNS
// answers, and change its answer.
var LookupIP = func(ctx context.Context, host string) ([]net.IP, error) {
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	out := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, a.IP)
	}
	return out, nil
}

// TargetHost is the host a connection forwards to: its serviceHost, or this
// machine's loopback when it names none (CD-024), without IPv6 brackets.
func TargetHost(c config.ConnectionEntry) string {
	h := strings.TrimSpace(c.ServiceHost)
	if h == "" {
		h = upstream.DefaultHost
	}
	return strings.TrimSuffix(strings.TrimPrefix(h, "["), "]")
}

// TargetOf is host:port as a snapshot writes it.
func TargetOf(host string, port int) string {
	return net.JoinHostPort(host, strconv.Itoa(port))
}

// Resolve returns the addresses host connects to: itself for an address,
// what the resolver answers for a name.
func Resolve(ctx context.Context, host string) ([]net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		return []net.IP{ip}, nil
	}
	ips, err := LookupIP(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("remote: %s resolves to no address", host)
	}
	return ips, nil
}

// The cloud metadata addresses RM-052 names besides 169.254.169.254, which
// the link-local range covers.
var (
	metadataAWSv6   = net.ParseIP("fd00:ec2::254")
	metadataAlibaba = net.ParseIP("100.100.100.200")
)

// Forbidden reports whether ip is a destination RM-052 refuses outright:
// link-local (169.254.0.0/16, fe80::/10, which hold the usual metadata
// address), unspecified, multicast, or a cloud metadata address outside
// those. Loopback and private addresses are not: forwarding to them is what
// the connection is for.
func Forbidden(ip net.IP) bool {
	switch {
	case ip == nil:
		return true
	case ip.IsLinkLocalUnicast(), ip.IsLinkLocalMulticast(), ip.IsUnspecified(), ip.IsMulticast():
		return true
	case ip.Equal(metadataAWSv6), ip.Equal(metadataAlibaba):
		return true
	}
	return false
}

// ForbiddenError names the address RM-052 refused.
type ForbiddenError struct {
	Host string
	IP   net.IP
}

func (e *ForbiddenError) Error() string {
	return fmt.Sprintf("remote: %s resolves to %s, a destination remote control never reaches (RM-052)", e.Host, e.IP)
}

// CheckForbidden returns a *ForbiddenError for the first forbidden address.
func CheckForbidden(host string, ips []net.IP) error {
	for _, ip := range ips {
		if Forbidden(ip) {
			return &ForbiddenError{Host: host, IP: ip}
		}
	}
	return nil
}

// IsLoopbackHost reports whether host -- a service host as configured, empty
// being upstream.DefaultHost -- is this machine's loopback: `localhost`, or a
// loopback address (127.0.0.0/8, ::1). A console may point a connection at
// nothing else (RM-081). It is decided on the text, not on what a name
// resolves to: a name that answers 127.0.0.1 today may answer anything
// tomorrow, and the tunnel follows it.
func IsLoopbackHost(host string) bool {
	h := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(host), "["), "]")
	if h == "" {
		h = upstream.DefaultHost
	}
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// Strings renders addresses in a stable order, the form an approval keeps.
func Strings(ips []net.IP) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(ips))
	for _, ip := range ips {
		s := ip.String()
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}
