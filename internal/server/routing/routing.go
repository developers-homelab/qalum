// Package routing resolves the effective request authority to a tunnel (HM).
//
// HM-001: authority from Host / :authority (trusted-hop branch lands in S3).
// HM-002: normalise authority: strip port → strip trailing dot → lowercase → punycode.
// HM-003/004: exact beats wildcard; wildcard matches exactly one label.
// HM-005: Control Host is reserved.
// HM-006: reserved-label list.
// HM-007/008: unmatched → 404, no fall-through to default tunnel.
package routing

import (
	"strings"
	"sync"

	"golang.org/x/net/idna"
)

// Domain represents a registered tunnel domain or the control host.
type Domain struct {
	ID             string
	Host           string // already-normalised label
	Default        bool
	ReservedLabels []string
}

// ControlHost is the FQDN serving the Control Channel (HM-005).
type ControlHost struct {
	Host string
}

// Match is the result of resolving an authority.
type Match struct {
	Kind     MatchKind
	Domain   *Domain
	Prefix   string // tunnel label, for tunnel-domain matches
	Wildcard bool   // matched via *.domain
}

type MatchKind int

const (
	MatchNone MatchKind = iota
	MatchControl
	MatchTunnel
	MatchCustom // registered custom domain (TLS-006), S3+
)

// Normalize implements HM-002: port strip, trailing dot, lowercase, punycode.
func Normalize(host string) string {
	h := host
	// Strip :port only for non-IPv6-literal hostnames (config domains are
	// hostnames; routing authorities from Host header carry no brackets).
	if i := strings.LastIndexByte(h, ':'); i >= 0 && !strings.Contains(h[i+1:], ":") {
		h = h[:i]
	}
	h = strings.TrimSuffix(h, ".")
	h = strings.ToLower(h)
	// Punycode (IDNA2008) for U-labels. Errors drop to the original ASCII form.
	if p, err := idna.ToASCII(h); err == nil {
		h = p
	}
	return h
}

// Resolver maps authorities to matches against a configured domain set.
type Resolver struct {
	control string // normalised control host
	// mu guards the two maps: the tunnel domains change at run time when an
	// administrator adds or removes one (DESIGN.qalum-settings.md).
	mu    sync.RWMutex
	exact map[string]*Domain // normalised host → domain (exact)
	wild  map[string]*Domain // parent → domain (wildcard *.parent)
}

// NewResolver builds a Resolver. controlHost.Host and each Domain.Host are
// normalised with HM-002.
func NewResolver(controlHost ControlHost, domains []Domain) *Resolver {
	r := &Resolver{control: Normalize(controlHost.Host)}
	r.exact, r.wild = domainMaps(domains)
	return r
}

// Replace swaps the tunnel domains for a new set; the control host stays.
func (r *Resolver) Replace(domains []Domain) {
	exact, wild := domainMaps(domains)
	r.mu.Lock()
	r.exact, r.wild = exact, wild
	r.mu.Unlock()
}

func domainMaps(domains []Domain) (exact, wild map[string]*Domain) {
	exact, wild = map[string]*Domain{}, map[string]*Domain{}
	for i := range domains {
		d := domains[i]
		nd := Normalize(d.Host)
		d.Host = nd
		// A domain host like "tunnel.example.com" supports:
		//   - exact match (the bare domain, which HM-004 forbids for wildcard)
		//   - wildcard *.tunnel.example.com (one label below the bare domain)
		parent := nd
		exact[nd] = &d
		wild[parent] = &d
	}
	return exact, wild
}

// Resolve returns the match for an authority. Order: control host (HM-005),
// exact domain (HM-003), wildcard (HM-004, exactly one label), custom domain.
// Unmatched → MatchNone (caller MUST 404, never fall through — HM-007/008).
func (r *Resolver) Resolve(authority string) Match {
	host := Normalize(authority)
	if host == r.control {
		return Match{Kind: MatchControl}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	// Exact match across all configured domain hosts and custom domains.
	if d, ok := r.exact[host]; ok {
		return Match{Kind: MatchTunnel, Domain: d, Wildcard: false, Prefix: labelOf(host, d.Host)}
	}
	// Wildcard: parent of host is a registered wildcard domain.
	parent := parentOf(host)
	if d, ok := r.wild[parent]; ok {
		// HM-004: wildcard matches exactly one label below the bare domain.
		// host = "<label>.<domain>"; parent = "<domain>". Ensure one label.
		if labelOf(host, parent) != "" && labelCount(host)-labelCount(parent) == 1 {
			return Match{Kind: MatchTunnel, Domain: d, Wildcard: true, Prefix: labelOf(host, parent)}
		}
	}
	return Match{Kind: MatchNone}
}

// labelOf returns the single label prefix of host relative to domain, or "".
// E.g. labelOf("demo.tunnel.example.com","tunnel.example.com") = "demo".
func labelOf(host, domain string) string {
	if host == domain {
		return ""
	}
	if strings.HasSuffix(host, "."+domain) {
		return strings.TrimSuffix(host, "."+domain)
	}
	return ""
}

// parentOf returns the parent of a host (everything after the first label).
func parentOf(host string) string {
	i := strings.IndexByte(host, '.')
	if i < 0 {
		return ""
	}
	return host[i+1:]
}

// labelCount counts the dot-separated labels in a normalised host.
func labelCount(host string) int {
	if host == "" {
		return 0
	}
	n := 1
	for i := 0; i < len(host); i++ {
		if host[i] == '.' {
			n++
		}
	}
	return n
}

// IsReserved reports whether a prefix is in the domain's reserved list or a
// reserved category. Default reserved labels: HM-006 recommended list.
func IsReserved(prefix string, reserved []string) bool {
	if prefix == "" {
		return false
	}
	if strings.HasPrefix(prefix, "_") || strings.HasPrefix(prefix, "xn--") {
		return true
	}
	for _, r := range reserved {
		if strings.EqualFold(r, prefix) {
			return true
		}
	}
	return false
}

// DefaultReservedLabels returns the HM-006 recommended list.
func DefaultReservedLabels() []string {
	return []string{
		"www", "api", "admin", "control", "mail", "smtp", "imap", "ftp",
		"ns", "mx", "autodiscover", "_domainkey", "_dmarc",
	}
}

// DefaultTunnelHost returns the host of the domain new tunnels are allocated
// under: the one marked default, or the only one configured. The server tells
// the client its public authority at allocation time so CD-003 has a host to
// rewrite the application's loopback URLs to.
func (r *Resolver) DefaultTunnelHost() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var only string
	n := 0
	for host, d := range r.exact {
		if d.Default {
			return host
		}
		only = host
		n++
	}
	if n == 1 {
		return only
	}
	return "" // ambiguous without an explicit default
}
