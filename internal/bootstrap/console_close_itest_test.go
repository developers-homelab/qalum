//go:build integration

package bootstrap

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/client"
)

// console_close_itest_test.go drives the W3 mutations that only mean something
// against a real Control Channel: closing one live tunnel from the console, and
// what the real client makes of that close.
//
// The half that cannot be tested with a fake is CN-054. The requirement is that
// the client treats the close as terminal, and the only way to know is to let a
// real client receive it.

// runningTunnel is a real tunnel plus the channel its result arrives on.
type runningTunnel struct {
	allocated  string
	publicHost string
	sessionID  string
	// keyID is the device key the tunnel was opened with.
	keyID  string
	result <-chan error
	stop   func()
}

// dialTunnel opens a real tunnel with a new device key for a machine called
// hostname, and returns without waiting for it to end.
func (c *liveConsole) dialTunnel(t *testing.T, principalID, hostname, prefix string) *runningTunnel {
	t.Helper()
	key := c.deviceKey(t, principalID, hostname)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("upstream ok"))
	}))
	port := upstreamPort(t, upstream.URL)

	ctx, cancel := context.WithCancel(context.Background())
	established := make(chan client.Established, 1)
	result := make(chan error, 1)
	go func() {
		result <- client.DialAndRun(ctx, client.ConnectOptions{
			ServerURL:       "ws://" + strings.TrimPrefix(c.base, "http://") + "/connect",
			DeviceKey:       key,
			Upstream:        client.Upstream{Port: port, Protocol: "http"},
			RequestedPrefix: prefix,
			Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
			OnEstablished:   func(e client.Established) { established <- e },
		})
	}()

	rt := &runningTunnel{keyID: key.KeyID, result: result, stop: func() { cancel(); upstream.Close() }}
	select {
	case e := <-established:
		rt.allocated = e.Allocated
		rt.publicHost = e.PublicHost
	case <-time.After(5 * time.Second):
		rt.stop()
		t.Fatal("tunnel did not establish within 5s")
	}

	// The session id is what the console names a connection by.
	deadline := time.Now().Add(3 * time.Second)
	for {
		for _, conn := range connections(t, c.api(t, consoleAPI+"admin/connections")) {
			if conn["prefix"] == rt.allocated {
				rt.sessionID, _ = conn["session_id"].(string)
			}
		}
		if rt.sessionID != "" {
			break
		}
		if time.Now().After(deadline) {
			rt.stop()
			t.Fatal("the tunnel never appeared in the live view")
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Cleanup(rt.stop)
	return rt
}

// post issues an authenticated console POST.
func (c *liveConsole) post(t *testing.T, path, token string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, c.base+path, nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Host = c.host
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, body
}

// CN-053/CN-054/CN-055 end to end: the tunnel stops serving, the client is told
// why in terms it can act on, and the name is free again immediately.
func TestClosingATunnelFromTheConsoleEndsItForTheClient(t *testing.T) {
	c := startLiveConsole(t, nil)
	tunnel := c.dialTunnel(t, c.adminID, "laptop", "demo")

	// It serves before the close.
	if code := c.requestThroughTunnel(t, tunnel.publicHost); code != http.StatusOK {
		t.Fatalf("tunnel returned %d before the close, want 200", code)
	}

	resp, body := c.post(t, consoleAPI+"admin/connections/"+tunnel.sessionID+"/close", c.token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("close = %d (%s)", resp.StatusCode, body)
	}
	var closed struct {
		Closed         string `json:"closed"`
		Reason         string `json:"reason"`
		PrefixReleased bool   `json:"prefix_released"`
	}
	if err := json.Unmarshal(body, &closed); err != nil {
		t.Fatalf("not JSON: %v (%s)", err, body)
	}
	if closed.Reason != "closed_by_owner" {
		t.Fatalf("reason = %q, want closed_by_owner", closed.Reason)
	}
	if !closed.PrefixReleased {
		t.Error("the response says the prefix was not released (CN-055)")
	}

	// The client ends, and knows why. This is the half a fake cannot show:
	// CN-054 is about what the client does with the close.
	select {
	case err := <-tunnel.result:
		if err == nil {
			t.Fatal("the client returned no error after the tunnel was closed")
		}
		if !isClosedByOwner(err) {
			t.Fatalf("client error = %v, want the closed-by-owner sentinel; the client cannot tell a deliberate close from a dropped connection", err)
		}
		// The exit-code mapping this feeds (CD-036: terminal, and not an
		// authentication failure) is asserted in internal/cli/connect, where
		// the mapping lives.
	case <-time.After(5 * time.Second):
		t.Fatal("the client did not notice the close within 5s")
	}

	// The live view drops it, and the public host stops serving.
	deadline := time.Now().Add(3 * time.Second)
	for {
		if len(connections(t, c.api(t, consoleAPI+"admin/connections"))) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the closed tunnel is still listed as live")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if code := c.requestThroughTunnel(t, tunnel.publicHost); code == http.StatusOK {
		t.Fatal("the public host still serves after the close")
	}

	// CN-055: the name is free at once, not after the grace window. A prefix
	// still held would answer 503 and the console would be asked why.
	if code := c.requestThroughTunnel(t, tunnel.publicHost); code == http.StatusServiceUnavailable {
		t.Fatalf("the prefix is still held in grace (503); an owner-initiated close frees it (CN-055)")
	}
}

// requestThroughTunnel makes a public request to a tunnel host and returns the
// status.
func (c *liveConsole) requestThroughTunnel(t *testing.T, publicHost string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, c.base+"/", nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Host = publicHost
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET through tunnel: %v", err)
	}
	defer resp.Body.Close()
	_, _ = io.ReadAll(resp.Body)
	return resp.StatusCode
}

func isClosedByOwner(err error) bool {
	return err != nil && (err == client.ErrClosedByOwner ||
		strings.Contains(err.Error(), "closed from the console"))
}

// CN-053: one credential can hold several tunnels, and closing one must not
// take the others with it. This is why the registry is keyed by session.
func TestClosingOneTunnelLeavesTheOthers(t *testing.T) {
	c := startLiveConsole(t, nil)
	first := c.dialTunnel(t, c.adminID, "laptop", "one")
	second := c.dialTunnel(t, c.adminID, "laptop", "two")

	resp, body := c.post(t, consoleAPI+"admin/connections/"+first.sessionID+"/close", c.token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("close = %d (%s)", resp.StatusCode, body)
	}

	select {
	case <-first.result:
	case <-time.After(5 * time.Second):
		t.Fatal("the addressed tunnel did not close")
	}
	select {
	case err := <-second.result:
		t.Fatalf("the other tunnel closed too: %v (CN-053)", err)
	case <-time.After(500 * time.Millisecond):
	}
	// And it still serves.
	if code := c.requestThroughTunnel(t, second.publicHost); code != http.StatusOK {
		t.Fatalf("the surviving tunnel returned %d, want 200", code)
	}
}

// ID-057 end to end: suspension returns only once the tunnels are down.
func TestSuspendingAUserClosesTheirLiveTunnels(t *testing.T) {
	c := startLiveConsole(t, nil)
	victim, err := c.deps.LocalAccounts.CreateOrUpdateAccount(
		context.Background(), "victim", "correct-horse-battery-staple", "Victim")
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	tunnel := c.dialTunnel(t, victim.ID, "laptop", "victim-app")

	resp, body := c.post(t, consoleAPI+"admin/users/"+victim.ID+"/suspend", c.token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("suspend = %d (%s)", resp.StatusCode, body)
	}

	// The channel is already closed when the call returns: a suspension that
	// leaves the tunnels running is not a suspension.
	select {
	case err := <-tunnel.result:
		if err == nil {
			t.Fatal("the client returned no error after its principal was suspended")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("suspension returned while the tunnel was still serving (ID-057)")
	}

	var out struct {
		ClosedTunnels int `json:"closed_tunnels"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	if out.ClosedTunnels != 1 {
		t.Errorf("closed_tunnels = %d, want 1", out.ClosedTunnels)
	}
	// And the credential still works once resumed, because suspension is not
	// revocation.
	if resp, body := c.post(t, consoleAPI+"admin/users/"+victim.ID+"/resume", c.token); resp.StatusCode != http.StatusOK {
		t.Fatalf("resume = %d (%s)", resp.StatusCode, body)
	}
	after := c.dialTunnel(t, victim.ID, "laptop", "victim-again")
	if after.allocated == "" {
		t.Fatal("a resumed user cannot open a tunnel")
	}
}

// ID-034/ID-035: revoking a device closes what it holds, and the client is told
// the credential is gone rather than that the connection dropped.
func TestRevokingADeviceClosesItsTunnel(t *testing.T) {
	c := startLiveConsole(t, nil)
	tunnel := c.dialTunnel(t, c.adminID, "laptop", "demo")

	// The live view names the device key the tunnel was opened with.
	credentialID := ""
	for _, conn := range connections(t, c.api(t, consoleAPI+"admin/connections")) {
		if conn["session_id"] == tunnel.sessionID {
			credentialID, _ = conn["credential_id"].(string)
		}
	}
	if credentialID != tunnel.keyID {
		t.Fatalf("live view credential id = %q, want the device key %q", credentialID, tunnel.keyID)
	}

	resp, body := c.authed(t, http.MethodDelete, consoleAPI+"me/devicekeys/"+credentialID, c.token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("revoke = %d (%s)", resp.StatusCode, body)
	}

	select {
	case err := <-tunnel.result:
		if err == nil {
			t.Fatal("the client returned no error after its credential was revoked")
		}
		// Revoked, not closed-by-owner: the difference is whether the
		// credential will work again.
		if isClosedByOwner(err) {
			t.Fatalf("a revocation was reported as an owner close: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the client did not notice the revocation within 5s")
	}
}

// AUD-002 asks the session row to distinguish an orderly end from a client that
// vanished. A QC run found it did not: a tunnel closed from the console recorded
// end_reason = client_disconnected, because to the wire loop a channel the
// server closed and a client that went away look identical -- so an
// administrator's action was filed against the user.
func TestTheSessionRowSaysWhoEndedTheTunnel(t *testing.T) {
	c := startLiveConsole(t, nil)

	// Closed from the console.
	closed := c.dialTunnel(t, c.adminID, "laptop", "by-console")
	resp, body := c.post(t, consoleAPI+"admin/connections/"+closed.sessionID+"/close", c.token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("close = %d (%s)", resp.StatusCode, body)
	}
	select {
	case <-closed.result:
	case <-time.After(5 * time.Second):
		t.Fatal("the tunnel did not close")
	}

	// Ended by the client itself, for contrast: that one is still the client.
	byClient := c.dialTunnel(t, c.adminID, "laptop", "by-client")
	byClient.stop()
	select {
	case <-byClient.result:
	case <-time.After(5 * time.Second):
		t.Fatal("the client tunnel did not end")
	}

	deadline := time.Now().Add(3 * time.Second)
	for {
		byConsole, err := c.deps.Sessions.SessionByID(context.Background(), closed.sessionID)
		if err != nil {
			t.Fatalf("SessionByID: %v", err)
		}
		client, err := c.deps.Sessions.SessionByID(context.Background(), byClient.sessionID)
		if err != nil {
			t.Fatalf("SessionByID: %v", err)
		}
		if byConsole.EndReason != "" && client.EndReason != "" {
			if byConsole.EndReason != "closed_by_owner" {
				t.Fatalf("the console-closed session recorded end_reason %q, want closed_by_owner: "+
					"the row blames the client for an administrator's action (AUD-002)", byConsole.EndReason)
			}
			if client.EndReason == "closed_by_owner" {
				t.Fatalf("a client that disconnected on its own recorded %q", client.EndReason)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("sessions not closed in time: %q / %q", byConsole.EndReason, client.EndReason)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The same for revocation: ID-035 makes the close reason distinguishable on the
// wire, and the durable record should agree with it -- whether the owner
// revoked the key or an administrator revoked it for them.
func TestRevocationIsRecordedAsRevocation(t *testing.T) {
	c := startLiveConsole(t, nil)
	bob, err := c.deps.LocalAccounts.CreateOrUpdateAccount(
		context.Background(), "bob", "correct-horse-battery-staple", "Bob")
	if err != nil {
		t.Fatalf("create bob: %v", err)
	}

	for _, tc := range []struct {
		name, owner, prefix string
		path                func(keyID string) string
	}{
		{"by the owner", c.adminID, "revoked-by-owner", func(keyID string) string {
			return consoleAPI + "me/devicekeys/" + keyID
		}},
		{"by an administrator", bob.ID, "revoked-by-admin", func(keyID string) string {
			return consoleAPI + "admin/users/" + bob.ID + "/devicekeys/" + keyID
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tunnel := c.dialTunnel(t, tc.owner, "laptop", tc.prefix)
			resp, body := c.authed(t, http.MethodDelete, tc.path(tunnel.keyID), c.token)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("revoke = %d (%s)", resp.StatusCode, body)
			}
			select {
			case <-tunnel.result:
			case <-time.After(5 * time.Second):
				t.Fatal("the tunnel did not close")
			}

			deadline := time.Now().Add(3 * time.Second)
			for {
				rec, err := c.deps.Sessions.SessionByID(context.Background(), tunnel.sessionID)
				if err != nil {
					t.Fatalf("SessionByID: %v", err)
				}
				if rec.EndReason != "" {
					if rec.EndReason != "revoked" {
						t.Fatalf("end_reason = %q, want revoked (AUD-002)", rec.EndReason)
					}
					return
				}
				if time.Now().After(deadline) {
					t.Fatal("the session was never closed")
				}
				time.Sleep(20 * time.Millisecond)
			}
		})
	}
}
