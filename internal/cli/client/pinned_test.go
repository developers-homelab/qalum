//go:build integration

package client

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/coder/websocket"
	wire "github.com/developers-homelab/qalum/pkg/protocol"
)

// pinned_test.go covers RM-055: a remotely opened tunnel reaches only the
// addresses its owner approved, however its host resolves later.

func fakeResolver(t *testing.T, answers map[string][]string) {
	t.Helper()
	old := lookupIP
	lookupIP = func(_ context.Context, host string) ([]net.IP, error) {
		var ips []net.IP
		for _, s := range answers[host] {
			ips = append(ips, net.ParseIP(s))
		}
		return ips, nil
	}
	t.Cleanup(func() { lookupIP = old })
}

func TestAPinnedUpstreamIsReachedOnlyAtApprovedAddresses(t *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer app.Close()
	_, port, _ := net.SplitHostPort(app.Listener.Addr().String())

	answers := map[string][]string{"app.internal": {"127.0.0.1"}}
	fakeResolver(t, answers)
	get := func(base string, approved []string) error {
		resp, err := UpstreamClient(base, false, "", approved).Get(base + "/")
		if err == nil {
			resp.Body.Close()
		}
		return err
	}
	base := "http://app.internal:" + port
	if err := get(base, []string{"127.0.0.1"}); err != nil {
		t.Fatalf("the approved address: %v", err)
	}
	// The name now also resolves somewhere new: a change to approve, not
	// one to route around by dialling the old address anyway.
	answers["app.internal"] = []string{"127.0.0.1", "10.0.0.9"}
	if err := get(base, []string{"127.0.0.1"}); !errors.Is(err, ErrAddressNotApproved) {
		t.Fatalf("with a new address = %v, want ErrAddressNotApproved", err)
	}
	answers["app.internal"] = []string{"169.254.169.254"}
	if err := get(base, []string{"127.0.0.1"}); !errors.Is(err, ErrAddressNotApproved) {
		t.Fatalf("moved elsewhere = %v, want ErrAddressNotApproved", err)
	}
	// An address literal is held to the list too.
	if err := get(app.URL, []string{"10.0.0.9"}); !errors.Is(err, ErrAddressNotApproved) {
		t.Fatalf("an unapproved literal = %v, want ErrAddressNotApproved", err)
	}
	// A tunnel nobody pinned connects as it always did.
	if err := get(app.URL, nil); err != nil {
		t.Fatalf("unpinned: %v", err)
	}
}

func TestATunnelPinnedElsewhereAnswersBadGatewayAndNeverReachesTheApp(t *testing.T) {
	hits := 0
	port := upstreamEcho(t, func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = w.Write([]byte("reached"))
	})
	// A plain request goes through the HTTP client, a WebSocket upgrade dials
	// the socket itself (upgrade.go); both are pinned.
	upgrade := map[string][]string{"Upgrade": {"websocket"}, "Connection": {"Upgrade"}, "Sec-Websocket-Key": {"x"}}
	for _, c := range []struct {
		name     string
		approved []string
		header   map[string][]string
		status   int
	}{
		{"approved", []string{"127.0.0.1"}, nil, http.StatusOK},
		{"not approved", []string{"10.0.0.9"}, nil, http.StatusBadGateway},
		{"upgrade approved", []string{"127.0.0.1"}, upgrade, http.StatusOK},
		{"upgrade not approved", []string{"10.0.0.9"}, upgrade, http.StatusBadGateway},
	} {
		t.Run(c.name, func(t *testing.T) {
			before := hits
			var resp wire.Frame
			s := newScriptedServer(t, func(t *testing.T, conn *websocket.Conn) {
				if _, err := serverRead(t, conn); err != nil {
					return
				}
				serverWrite(t, conn, wire.Frame{T: wire.TypeAlloc, Proto: wire.ProtocolVersion, Prefix: "demo", Allocated: "demo"})
				serverWrite(t, conn, wire.Frame{T: wire.TypeReq, SID: "s-1", Method: http.MethodGet, Path: "/", H: c.header})
				resp, _ = serverRead(t, conn)
			})
			_ = runClient(t, s, ConnectOptions{
				Upstream:        Upstream{Host: "127.0.0.1", Port: port, Addresses: c.approved},
				RequestedPrefix: "demo",
			})
			<-s.done
			if resp.T != wire.TypeResp || resp.Status != c.status {
				t.Fatalf("response = %+v, want status %d", resp, c.status)
			}
			if reached := hits > before; reached != (c.status == http.StatusOK) {
				t.Fatalf("the application was reached: %v", reached)
			}
		})
	}
}
