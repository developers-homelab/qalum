// Package trust resolves forwarded metadata under the trusted-proxy model
// (S3: TP-001~016). The server MUST NOT trust forwarded headers from
// arbitrary peers. Only when the immediate transport peer is a Trusted Hop
// (matching a configured CIDR) may forwarded metadata be used, and even then
// the chain is walked right-to-left to select the originating address.
package trust

import (
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"

	"github.com/developers-homelab/qalum/internal/server/proxyproto"
)

// isValidIP reports whether s is a valid IP address (no port). controls forwarded-metadata trust (S3, TP-002/TP-007).
// Exactly one of TrustedProxies or TrustedHopCount should be set.
type Config struct {
	// TrustedProxies is the list of CIDR ranges whose connections may carry
	// trusted forwarded metadata (TP-002). Empty by default (TP-003).
	TrustedProxies []string

	// TrustedHopCount selects the n-th entry from the right of the forwarded
	// chain (TP-007). Mutually exclusive with TrustedProxies.
	TrustedHopCount *int

	// Logger receives the misconfiguration warnings below. Nil logs to
	// slog.Default().
	Logger *slog.Logger
}

// Two proxy misconfigurations make every recorded client address the proxy's
// own -- in the session and audit rows, in the AUTH-025 address comparison,
// and in the per-source throttles -- and neither produces an error. Each is
// reported once per process: the server builds several resolvers from the
// same configuration, and one line is enough to point at the setting.
var (
	// A private peer sent forwarded headers and is not a trusted hop: most
	// likely the reverse proxy, left out of trustedProxies (TP-004).
	warnedIgnoredForwarding atomic.Bool
	// Every address in the chain is a trusted hop: the trusted ranges cover
	// the clients as well as the proxy (TP-008).
	warnedAllTrustedChain atomic.Bool
)

// isValidIP reports whether s is a valid bare IP address (no port).
func isValidIP(s string) bool {
	_, err := netip.ParseAddr(s)
	return err == nil
}

// Resolver determines the effective client IP, scheme, and host from a
// request, honouring forwarded metadata only when the transport peer is
// a trusted hop (TP-001/TP-004).
type Resolver struct {
	trustedPrefixes []netip.Prefix
	hopCount        *int
	logger          *slog.Logger
}

// NewResolver builds a Resolver from the config. An entry is a CIDR block or a
// single address, which trusts exactly that address (/32 or /128) -- the
// validator accepts both, and a bare address used to be dropped here, so a
// configuration that looked right trusted nobody. Entries that are neither
// are skipped (the validator refuses them before this runs).
func NewResolver(cfg Config) *Resolver {
	r := &Resolver{logger: cfg.Logger}
	if r.logger == nil {
		r.logger = slog.Default()
	}
	for _, entry := range cfg.TrustedProxies {
		if p, err := netip.ParsePrefix(entry); err == nil {
			r.trustedPrefixes = append(r.trustedPrefixes, p)
			continue
		}
		if a, err := netip.ParseAddr(entry); err == nil {
			a = a.Unmap()
			r.trustedPrefixes = append(r.trustedPrefixes, netip.PrefixFrom(a, a.BitLen()))
		}
	}
	if cfg.TrustedHopCount != nil {
		hc := *cfg.TrustedHopCount
		r.hopCount = &hc
	}
	return r
}

// IsTrustedHop reports whether the given IP address is within a configured
// trusted-proxy CIDR range (TP-002/TP-004).
func (r *Resolver) IsTrustedHop(ip string) bool {
	if r == nil || len(r.trustedPrefixes) == 0 {
		return false
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		// Try splitting host:port
		if h, _, err := net.SplitHostPort(ip); err == nil {
			addr, err = netip.ParseAddr(h)
			if err != nil {
				return false
			}
		} else {
			return false
		}
	}
	for _, p := range r.trustedPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// ForwardedInfo is the resolved forwarded metadata from a trusted hop.
type ForwardedInfo struct {
	// ClientIP is the originating client address (TP-006: right-to-left walk).
	ClientIP string
	// FromTrustedHop reports whether the immediate peer is a Trusted Hop, so
	// headers it passes on may be believed: the peer is inside
	// trustedProxies, or, under trustedHopCount, the request carries the chain
	// those hops append -- a request without it reached the server directly.
	// It is OBS-004's question for traceparent. A PROXY header's address is
	// the client, not a hop, and does not make this true (TP-013).
	FromTrustedHop bool
	// ClientIPTrusted reports whether ClientIP was established by the proxy
	// configuration rather than read off a socket nothing vouched for: it came
	// through a Trusted Hop (FromTrustedHop), or a PROXY protocol header named
	// it. It is the client_address_trusted of the session, console and audit
	// rows (TP-004). It used to be IsTrustedHop(peer), which knows only the
	// CIDR ranges, so every address taken by hop count was recorded as
	// untrusted.
	ClientIPTrusted bool
	// Scheme is the original scheme (TP-015: from Forwarded proto= or
	// X-Forwarded-Proto; defaults to the listener's scheme when untrusted).
	Scheme string
	// Host is the original host (TP-014: from Forwarded host= or
	// X-Forwarded-Host; used for HM-001 trusted-hop branch).
	Host string
}

// Resolve extracts forwarded metadata from the request, honouring TP-001
// (only from trusted peers), TP-005 (Forwarded preferred over X-Forwarded-*),
// TP-006 (right-to-left chain walk), and TP-009 (discard malformed entries).
//
// When the immediate peer is not a trusted hop, all forwarded metadata is
// ignored and stripped (TP-004), and the transport peer address is used.
func (r *Resolver) Resolve(req *http.Request) ForwardedInfo {
	info := r.resolve(req)
	// A PROXY protocol listener refuses connections without a header, so the
	// peer address a header named was established by the infrastructure
	// (TP-011). Asking whether that address is itself a trusted proxy is the
	// wrong question, and its answer was "no" for every client the balancer
	// reported.
	info.ClientIPTrusted = info.FromTrustedHop || proxyproto.AddressFromHeader(req.Context())
	return info
}

func (r *Resolver) resolve(req *http.Request) ForwardedInfo {
	// The transport peer is the remote address of the TCP connection.
	peerIP := req.RemoteAddr
	if h, _, err := net.SplitHostPort(peerIP); err == nil {
		peerIP = h
	}

	info := ForwardedInfo{
		ClientIP: peerIP,
		Scheme:   schemeFromRequest(req),
		Host:     req.Host,
	}

	if r == nil {
		return info
	}

	// In hopCount mode (TP-007), the peer is implicitly trusted; the n-th
	// entry from the right is selected regardless of CIDR membership.
	if r.hopCount != nil {
		// TP-005: prefer Forwarded over X-Forwarded-* when present.
		if fwd := req.Header.Get("Forwarded"); fwd != "" {
			return r.resolveForwarded(fwd, peerIP, req.Host)
		}
		return r.resolveLegacy(req, peerIP)
	}

	if !r.IsTrustedHop(peerIP) {
		// TP-004: not a trusted hop — ignore all forwarded metadata.
		r.warnIgnoredForwarding(req, peerIP)
		return info
	}

	// TP-005: prefer Forwarded (RFC 7239) over X-Forwarded-* when present.
	// Fall back to X-Forwarded-* legacy headers only when no Forwarded header
	// is present.
	if fwd := req.Header.Get("Forwarded"); fwd != "" {
		info = r.resolveForwarded(fwd, peerIP, req.Host)
	} else {
		info = r.resolveLegacy(req, peerIP)
	}
	// The peer is a configured proxy, so the address it yields -- the
	// chain's, or its own when the chain names no one else (TP-008) -- came
	// through infrastructure the operator vouched for.
	info.FromTrustedHop = true
	return info
}

// resolveForwarded parses RFC 7239 Forwarded header. Each forwarded element
// in the comma-separated list represents a hop; the rightmost is the
// immediate trusted hop, and we walk right-to-left to find the originating
// client (TP-006).
func (r *Resolver) resolveForwarded(fwd string, peerIP, reqHost string) ForwardedInfo {
	// RFC 7239 comma-separated list; the rightmost is nearest to us.
	entries := splitForwarded(fwd)
	info := ForwardedInfo{
		ClientIP: peerIP,
		Host:     reqHost,
	}

	// Walk right-to-left (TP-006).
	walked, found := false, false
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		forIP := e["for"]
		if forIP == "" {
			continue
		}
		// Strip optional port: [ip]:port or ip:port
		normalized := stripPort(forIP)
		if normalized == "" || !isValidIP(normalized) {
			// TP-009: discard malformed entry, don't reject.
			continue
		}
		// hopCount mode: handled below, skip the trust-chain walk.
		if r.hopCount != nil {
			continue
		}
		walked = true
		// Is this entry a trusted hop? If so, continue walking left.
		if r.IsTrustedHop(normalized) {
			continue
		}
		// Found the originating client (first non-trusted from the right).
		info.ClientIP = normalized
		found = true
		break
	}
	if walked && !found {
		r.warnAllTrustedChain(peerIP)
	}

	// For hopCount mode: select the n-th entry from the right. Hop count
	// trusts every peer by position, so only a request carrying the chain came
	// through the trusted hops; without it the peer reached the server
	// directly, and its own address stands.
	if r.hopCount != nil && *r.hopCount > 0 {
		for i := len(entries) - 1; i >= 0; i-- {
			forIP := stripPort(entries[i]["for"])
			if forIP == "" || !isValidIP(forIP) {
				continue // TP-009
			}
			// Count valid entries from right.
			fromRight := len(entries) - i
			if fromRight == *r.hopCount {
				info.ClientIP = forIP
				info.FromTrustedHop = true
				break
			}
		}
	}

	// Also extract host= and proto= from the nearest (rightmost) trusted entry.
	if len(entries) > 0 {
		nearest := entries[len(entries)-1]
		if h := nearest["host"]; h != "" {
			info.Host = h
		}
		if p := nearest["proto"]; p != "" {
			info.Scheme = p
		}
	}

	return info
}

// resolveLegacy parses X-Forwarded-For, X-Forwarded-Proto, X-Forwarded-Host
// (TP-005: only when Forwarded is absent).
func (r *Resolver) resolveLegacy(req *http.Request, peerIP string) ForwardedInfo {
	xff := req.Header.Get("X-Forwarded-For")
	info := ForwardedInfo{
		ClientIP: peerIP,
		Scheme:   req.Header.Get("X-Forwarded-Proto"),
		Host:     req.Header.Get("X-Forwarded-Host"),
	}
	if info.Scheme == "" {
		info.Scheme = schemeFromRequest(req)
	}
	if info.Host == "" {
		info.Host = req.Host
	}

	if xff != "" {
		// TP-006: walk right-to-left, discard trusted hops.
		parts := strings.Split(xff, ",")

		// hopCount mode: select the n-th valid entry from the right (TP-007);
		// only a request carrying it came through the trusted hops, as in
		// resolveForwarded.
		if r.hopCount != nil && *r.hopCount > 0 {
			validCount := 0
			for i := len(parts) - 1; i >= 0; i-- {
				ip := stripPort(strings.TrimSpace(parts[i]))
				if ip == "" || !isValidIP(ip) {
					continue // TP-009
				}
				validCount++
				if validCount == *r.hopCount {
					info.ClientIP = ip
					info.FromTrustedHop = true
					break
				}
			}
		} else {
			// CIDR mode: discard trusted hops, select first non-trusted.
			walked, found := false, false
			for i := len(parts) - 1; i >= 0; i-- {
				ip := stripPort(strings.TrimSpace(parts[i]))
				if ip == "" || !isValidIP(ip) {
					continue // TP-009
				}
				walked = true
				if r.IsTrustedHop(ip) {
					continue
				}
				info.ClientIP = ip
				found = true
				break
			}
			if walked && !found {
				r.warnAllTrustedChain(peerIP)
			}
		}
	}

	return info
}

// warnIgnoredForwarding reports forwarded headers dropped from an untrusted
// private peer, once. A public peer is left alone: a server facing the
// internet receives these headers from its clients' own forward proxies, and
// trusting one of those would be the mistake, not the fix. Only the peer is
// logged; the header values are the client's to choose.
func (r *Resolver) warnIgnoredForwarding(req *http.Request, peerIP string) {
	if strings.TrimSpace(req.Header.Get("Forwarded")) == "" &&
		strings.TrimSpace(req.Header.Get("X-Forwarded-For")) == "" {
		return
	}
	addr, err := netip.ParseAddr(peerIP)
	if err != nil {
		return
	}
	addr = addr.Unmap()
	if !addr.IsLoopback() && !addr.IsPrivate() && !addr.IsLinkLocalUnicast() {
		return
	}
	if !warnedIgnoredForwarding.CompareAndSwap(false, true) {
		return
	}
	r.logger.Warn("forwarded headers from a peer outside proxy.trustedProxies were ignored, "+
		"so the client address recorded is the peer's own (TP-004); if the peer is the reverse "+
		"proxy in front of qalum, add its address to proxy.trustedProxies",
		"peer", peerIP)
}

// warnAllTrustedChain reports, once, a forwarded chain in which every address
// is a trusted hop. The peer is kept as TP-008 requires; when that happens to
// ordinary requests, the trusted ranges cover the clients as well as the proxy.
func (r *Resolver) warnAllTrustedChain(peerIP string) {
	if !warnedAllTrustedChain.CompareAndSwap(false, true) {
		return
	}
	r.logger.Warn("every address in the forwarded chain is in proxy.trustedProxies, "+
		"so the client address recorded is the proxy's own (TP-008); if clients reach the "+
		"proxy from inside those ranges, narrow proxy.trustedProxies to the proxy's own addresses",
		"peer", peerIP)
}

// StripForwarded removes all forwarded metadata headers from the request
// (TP-004: strip when not trusted; TP-001: never trust from arbitrary peers).
// Also strips X-Qalum-* reserved headers (HH-001).
func StripForwarded(h http.Header) {
	h.Del("Forwarded")
	h.Del("X-Forwarded-For")
	h.Del("X-Forwarded-Proto")
	h.Del("X-Forwarded-Host")
	h.Del("X-Real-Ip")

	// HH-001: strip QALUM-reserved headers inbound.
	for k := range h {
		if strings.HasPrefix(http.CanonicalHeaderKey(k), "X-Qalum-") {
			h.Del(k)
		}
	}
}

// StripResponseReserved removes QALUM-reserved headers from a tunnelled
// application's response (HH-002: tunnelled app is untrusted, cannot set
// QALUM signalling headers). Every value of such a header goes with it.
func StripResponseReserved(h http.Header) {
	for k := range h {
		if strings.HasPrefix(http.CanonicalHeaderKey(k), "X-Qalum-") {
			delete(h, k)
		}
	}
}

// --- helpers ---

// splitForwarded parses the comma-separated RFC 7239 Forwarded header into a
// list of key→value maps. Each element is a semicolon-separated set of
// key=value pairs. Values may be quoted.
func splitForwarded(fwd string) []map[string]string {
	var entries []map[string]string
	for _, raw := range strings.Split(fwd, ",") {
		e := map[string]string{}
		for _, kv := range strings.Split(raw, ";") {
			kv = strings.TrimSpace(kv)
			if kv == "" {
				continue
			}
			idx := strings.IndexByte(kv, '=')
			if idx < 0 {
				continue
			}
			k := strings.ToLower(strings.TrimSpace(kv[:idx]))
			v := strings.TrimSpace(kv[idx+1:])
			// Strip optional quotes.
			v = strings.Trim(v, "\"")
			e[k] = v
		}
		if len(e) > 0 {
			entries = append(entries, e)
		}
	}
	return entries
}

// stripPort removes a trailing :port from an IP address, handling IPv6
// bracket notation (TP-010).
func stripPort(addr string) string {
	// IPv6 bracketed: [2001:db8::1]:443
	if strings.HasPrefix(addr, "[") {
		if end := strings.IndexByte(addr, ']'); end >= 0 {
			return addr[1:end]
		}
		return "" // malformed
	}
	// IPv4:port
	if h, _, err := net.SplitHostPort(addr); err == nil {
		return h
	}
	return addr
}

// schemeFromRequest derives the scheme from TLS state or defaults to http.
func schemeFromRequest(req *http.Request) string {
	if req.TLS != nil {
		return "https"
	}
	return "http"
}
