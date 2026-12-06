// Package upstream classifies the address a tunnel forwards to, so the client
// can say what is about to be exposed (CD-024..CD-027).
//
// Nothing here refuses an address. A jump host exposing another machine on the
// internal network is a legitimate use, and a client that refused it would be
// worked around rather than heeded. What it does is tell the user which of
// three things they are doing, in the words the design fixes.
package upstream

import (
	"context"

	"github.com/developers-homelab/qalum/internal/cli/i18n"
	"net"
	"strings"
)

// DefaultHost is what a tunnel forwards to unless told otherwise (CD-024).
const DefaultHost = "127.0.0.1"

// Class is what an upstream address turns out to be.
type Class int

const (
	// Loopback is this machine, and needs no warning.
	Loopback Class = iota
	// OtherHost is a machine other than this one (CD-027).
	OtherHost
	// LinkLocal covers the cloud metadata endpoints (CD-025). It is separate
	// from OtherHost because the consequence is different in kind: 169.254.169.254
	// hands out this instance's IAM credentials to anyone who asks, with no
	// authentication at all.
	LinkLocal
)

// Finding is what to tell the user about one upstream.
type Finding struct {
	Class Class
	// Resolved is the address the name actually resolved to, which is what
	// the classification was made on (CD-026).
	Resolved string
	// Warning is the line to print, empty for a loopback upstream.
	Warning string
}

// Warned reports whether there is anything to say.
func (f Finding) Warned() bool { return f.Warning != "" }

// Resolver looks a host up. Injectable so a test can classify a name without
// depending on what DNS says today.
type Resolver interface {
	LookupIP(ctx context.Context, host string) ([]net.IP, error)
}

type netResolver struct{}

func (netResolver) LookupIP(ctx context.Context, host string) ([]net.IP, error) {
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

// Classify resolves host and reports what it is.
//
// CD-026: the judgement is made on the address actually connected to, never on
// the string the user typed. `--service-host metadata.google.internal`
// resolves to 169.254.169.254, and a filter that compared strings would be
// bypassed by one line of configuration.
func Classify(ctx context.Context, host string) Finding {
	return ClassifyWith(ctx, netResolver{}, host)
}

// ClassifyWith is Classify against a given resolver.
func ClassifyWith(ctx context.Context, r Resolver, host string) Finding {
	host = strings.TrimSpace(host)
	if host == "" {
		host = DefaultHost
	}
	// Strip a bracketed IPv6 literal, which is how a host:port form writes one.
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")

	ips := resolve(ctx, r, host)
	if len(ips) == 0 {
		// Nothing resolved. Saying so is more useful than silence: the tunnel
		// is about to fail, and the reason is here rather than in a connection
		// error later.
		return Finding{
			Class:    OtherHost,
			Resolved: host,
			Warning:  i18n.T("upstream.unresolved", "Host", host),
		}
	}

	// The strongest finding across every address the name resolves to. A name
	// with one loopback and one link-local answer is a link-local upstream:
	// which one is used is up to the connection attempt, so the warning has to
	// cover the worse case.
	worst := Finding{Class: Loopback, Resolved: ips[0].String()}
	for _, ip := range ips {
		switch {
		case isLinkLocal(ip):
			return linkLocalFinding(ip)
		case !ip.IsLoopback():
			worst = Finding{
				Class:    OtherHost,
				Resolved: ip.String(),
				Warning:  i18n.T("upstream.otherHost", "Ip", ip.String()),
			}
		}
	}
	return worst
}

func resolve(ctx context.Context, r Resolver, host string) []net.IP {
	if ip := net.ParseIP(host); ip != nil {
		return []net.IP{ip}
	}
	ips, err := r.LookupIP(ctx, host)
	if err != nil {
		return nil
	}
	return ips
}

// metadataV4 is the address every major cloud serves instance metadata on.
var metadataV4 = net.ParseIP("169.254.169.254")

func linkLocalFinding(ip net.IP) Finding {
	if ip.Equal(metadataV4) {
		return Finding{
			Class:    LinkLocal,
			Resolved: ip.String(),
			Warning:  i18n.T("upstream.metadata", "Ip", ip.String()),
		}
	}
	return Finding{
		Class:    LinkLocal,
		Resolved: ip.String(),
		Warning:  i18n.T("upstream.linkLocal", "Ip", ip.String()),
	}
}

// isLinkLocal covers IPv4 169.254.0.0/16 and IPv6 fe80::/10 (CD-025).
func isLinkLocal(ip net.IP) bool {
	return ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast()
}

// ReachabilityWarning is the English of the CD-022 line, stated separately from
// the upstream finding so that "this is public" and "this is not even my
// machine" are two facts rather than one blurred one. The command renders it
// from the catalogue (upstream.reachability); a test holds the two equal.
const ReachabilityWarning = "⚠  the upstream is now publicly reachable; anyone with the URL can reach it"
