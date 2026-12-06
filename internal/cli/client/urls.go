package client

import "strings"

// The two URL builders live here rather than in the connect command because
// both callers that open a tunnel need them and must agree: the daemon, which
// owns tunnels (invariant 4), and `connect --foreground`. A second copy in the
// command would be the kind of drift that shows up as one path dialling wss://
// and the other ws:// against the same server.

// ServerURL builds the Control Channel URL from a configured control host. The
// host may be a bare authority (control.example.com) or a full URL
// (http://127.0.0.1:18080). http becomes ws, https becomes wss, and a bare
// host defaults to wss because a public deployment is TLS-only.
func ServerURL(controlHost string) string {
	controlHost = strings.TrimSpace(controlHost)
	if controlHost == "" {
		return ""
	}
	var scheme, host string
	if i := strings.Index(controlHost, "://"); i >= 0 {
		scheme = controlHost[:i]
		host = controlHost[i+3:]
	} else {
		scheme = "https"
		host = controlHost
	}
	wsScheme := "wss"
	if scheme == "http" {
		wsScheme = "ws"
	}
	return wsScheme + "://" + host + "/connect"
}

// PublicURL builds the address the tunnel answers on. The authority comes from
// the server (HH-003): the client cannot derive it from the control host it
// dialled, which may be an entirely different name.
func PublicURL(publicHost string) string {
	publicHost = strings.TrimSpace(publicHost)
	if publicHost == "" {
		return ""
	}
	if strings.Contains(publicHost, "://") {
		return publicHost
	}
	return "https://" + publicHost
}
