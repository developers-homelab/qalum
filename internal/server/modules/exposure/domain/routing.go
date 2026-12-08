package domain

import (
	"strings"
	"sync"

	"golang.org/x/net/idna"

	"github.com/developers-homelab/qalum/internal/server/modules/exposure/contracts"
)

// NormalizeHost implements HM-002: port strip -> trailing dot -> lowercase -> punycode.
func NormalizeHost(host string) string {
	h := strings.TrimSpace(host)
	if i := strings.LastIndexByte(h, ':'); i >= 0 && !strings.Contains(h[i+1:], ":") {
		h = h[:i]
	}
	h = strings.TrimSuffix(h, ".")
	h = strings.ToLower(h)
	if p, err := idna.ToASCII(h); err == nil {
		h = p
	}
	return h
}

// DefaultReservedLabels returns the HM-006 recommended reserved prefix labels.
func DefaultReservedLabels() []string {
	return []string{
		"www", "api", "admin", "control", "mail", "smtp", "imap", "ftp",
		"ns", "mx", "autodiscover", "_domainkey", "_dmarc",
	}
}

// IsReservedLabel reports whether prefix falls under HM-006's reserved labels or prefixes.
func IsReservedLabel(prefix string, reserved []string) bool {
	if prefix == "" {
		return false
	}
	lower := strings.ToLower(strings.TrimSpace(prefix))
	if strings.HasPrefix(lower, "_") || strings.HasPrefix(lower, "xn--") {
		return true
	}
	for _, r := range reserved {
		if strings.EqualFold(r, lower) {
			return true
		}
	}
	return false
}

// HostResolver maps incoming request authorities to the Control Host or a
// registered tunnel domain (HM-001..HM-008).
type HostResolver struct {
	control string

	mu    sync.RWMutex
	exact map[string]*contracts.Domain
	wild  map[string]*contracts.Domain
}

// NewHostResolver builds a HostResolver for controlHost and domains.
func NewHostResolver(controlHost string, domains []contracts.Domain) *HostResolver {
	r := &HostResolver{control: NormalizeHost(controlHost)}
	r.exact, r.wild = buildDomainMaps(domains)
	return r
}

// Replace atomically swaps the dynamic tunnel domains while keeping controlHost.
func (r *HostResolver) Replace(domains []contracts.Domain) {
	exact, wild := buildDomainMaps(domains)
	r.mu.Lock()
	r.exact, r.wild = exact, wild
	r.mu.Unlock()
}

// IsReserved reports whether prefix is reserved on the default (or any configured) domain.
func (r *HostResolver) IsReserved(prefix string) bool {
	if IsReservedLabel(prefix, DefaultReservedLabels()) {
		return true
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, d := range r.exact {
		if IsReservedLabel(prefix, d.ReservedLabels) {
			return true
		}
	}
	return false
}

func buildDomainMaps(domains []contracts.Domain) (exact, wild map[string]*contracts.Domain) {
	exact, wild = map[string]*contracts.Domain{}, map[string]*contracts.Domain{}
	for i := range domains {
		d := domains[i]
		nd := NormalizeHost(d.Host)
		if nd == "" {
			continue
		}
		d.Host = nd
		d.ReservedLabels = append([]string(nil), d.ReservedLabels...)
		exact[nd] = &d
		wild[nd] = &d
	}
	return exact, wild
}

// Resolve resolves authority in HM order: Control Host (HM-005), exact domain
// (HM-003), single-label wildcard *.domain (HM-004), otherwise MatchNone (HM-007/008).
func (r *HostResolver) Resolve(authority string) contracts.HostMatch {
	host := NormalizeHost(authority)
	if r.control != "" && host == r.control {
		return contracts.HostMatch{Kind: contracts.MatchControl}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if d, ok := r.exact[host]; ok {
		cp := *d
		return contracts.HostMatch{Kind: contracts.MatchTunnel, Domain: &cp, Wildcard: false, Prefix: labelOf(host, d.Host)}
	}
	parent := parentOf(host)
	if d, ok := r.wild[parent]; ok {
		lbl := labelOf(host, parent)
		if lbl != "" && labelCount(host)-labelCount(parent) == 1 {
			cp := *d
			return contracts.HostMatch{Kind: contracts.MatchTunnel, Domain: &cp, Wildcard: true, Prefix: lbl}
		}
	}
	return contracts.HostMatch{Kind: contracts.MatchNone}
}

// DefaultTunnelHost returns the host of the default domain, or the sole configured domain.
func (r *HostResolver) DefaultTunnelHost() string {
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
	return ""
}

func labelOf(host, domain string) string {
	if host == domain {
		return ""
	}
	if strings.HasSuffix(host, "."+domain) {
		return strings.TrimSuffix(host, "."+domain)
	}
	return ""
}

func parentOf(host string) string {
	i := strings.IndexByte(host, '.')
	if i < 0 {
		return ""
	}
	return host[i+1:]
}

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
