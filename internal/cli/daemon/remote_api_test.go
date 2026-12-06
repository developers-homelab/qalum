package daemon

import (
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/config"
)

func TestDesktopRemotePermissionDistinguishesPolicyFromTargetEligibility(t *testing.T) {
	for _, tc := range []struct {
		name      string
		c         config.ConnectionEntry
		available bool
	}{
		{"loopback", config.ConnectionEntry{ServicePort: 3000}, true},
		{"private", config.ConnectionEntry{ServiceHost: "192.168.2.10", ServicePort: 3000}, true},
		{"automatic", config.ConnectionEntry{ServiceAuto: true}, false},
		{"invalid port", config.ConnectionEntry{ServicePort: 0}, false},
		{"metadata", config.ConnectionEntry{ServiceHost: "169.254.169.254", ServicePort: 80}, false},
		{"metadata ipv6", config.ConnectionEntry{ServiceHost: "fd00:ec2::254", ServicePort: 80}, false},
		{"multicast", config.ConnectionEntry{ServiceHost: "224.0.0.1", ServicePort: 80}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, allowed := range []bool{true, false} {
				p := remotePermission("web", tc.c, allowed)
				if p.Allowed != allowed || p.Available != tc.available || p.Name != "web" || p.ServiceProtocol != "http" || p.ServiceHost == "" {
					t.Fatalf("permission = %+v", p)
				}
				if (p.Reason != "") == tc.available {
					t.Fatalf("eligibility reason = %q, available %v", p.Reason, tc.available)
				}
			}
		})
	}
}
