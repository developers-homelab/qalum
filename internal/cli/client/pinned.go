package client

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
)

// pinned.go holds a remotely opened tunnel to the addresses its owner approved
// (RM-055).
//
// The daemon checks the target when the command arrives, but the tunnel then
// resolves the host again for every request it forwards. Without this the
// check would cover one moment: a name that later resolves somewhere new --
// another machine on the internal network, a metadata endpoint -- would be
// reached through a public address its owner never saw.

// ErrAddressNotApproved is a connection the pinning refused.
var ErrAddressNotApproved = errors.New("client: the upstream resolves to an address that was not approved")

// lookupIP is the resolver; tests replace it.
var lookupIP = func(ctx context.Context, host string) ([]net.IP, error) {
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	ips := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		ips = append(ips, a.IP)
	}
	return ips, nil
}

// PinnedDial dials addr only at the approved addresses: the host is resolved
// now, and every address it resolves to must be among them, or the
// connection is refused -- a new address is a change its owner has to
// approve, not one to work around. An empty list pins nothing.
func PinnedDial(approved []string) func(ctx context.Context, network, addr string) (net.Conn, error) {
	d := &net.Dialer{}
	if len(approved) == 0 {
		return d.DialContext
	}
	ok := make(map[string]bool, len(approved))
	for _, s := range approved {
		if ip := net.ParseIP(strings.TrimSpace(s)); ip != nil {
			ok[ip.String()] = true
		}
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		ips := []net.IP{net.ParseIP(host)}
		if ips[0] == nil {
			if ips, err = lookupIP(ctx, host); err != nil {
				return nil, err
			}
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("%w: %s resolves to nothing", ErrAddressNotApproved, host)
		}
		for _, ip := range ips {
			if !ok[ip.String()] {
				return nil, fmt.Errorf("%w: %s resolves to %s", ErrAddressNotApproved, host, ip)
			}
		}
		var last error
		for _, ip := range ips {
			c, err := d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return c, nil
			}
			last = err
		}
		return nil, last
	}
}
