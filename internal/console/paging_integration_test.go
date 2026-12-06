//go:build integration

package console

import (
	"fmt"
	"net/http"
	"testing"
	"time"
)

func TestOwnDeviceKeysAndConnectionsArePaged(t *testing.T) {
	h := newReadHarness(t)
	alice := h.account(t, "alice", "correct-horse-battery-staple")
	token := h.tokenFor(t, "alice")
	for i := 0; i < 3; i++ {
		h.deviceKey(t, alice.ID, fmt.Sprintf("box-%d", i))
		time.Sleep(2 * time.Millisecond)
		h.live.conns = append(h.live.conns, Connection{
			SessionID: fmt.Sprintf("s%d", i), PrincipalID: alice.ID, StartedAt: time.Now().Add(time.Duration(i) * time.Second),
		})
	}

	for _, tc := range []struct{ path, key string }{
		{"me/devicekeys", "device_keys"},
		{"me/connections", "connections"},
	} {
		first := decode(t, h.get(t, PathPrefix+tc.path+"?limit=2", withBearer(token)))
		next, _ := first["next_cursor"].(string)
		if n := len(first[tc.key].([]interface{})); n != 2 || next == "" {
			t.Fatalf("%s first page: %d items, next %q; want 2 and a cursor", tc.path, n, next)
		}
		second := decode(t, h.get(t, PathPrefix+tc.path+"?limit=2&cursor="+next, withBearer(token)))
		if n := len(second[tc.key].([]interface{})); n != 1 || second["next_cursor"] != "" {
			t.Fatalf("%s second page: %d items, next %v; want 1 and the end", tc.path, n, second["next_cursor"])
		}
		if bad := h.get(t, PathPrefix+tc.path+"?cursor=not-a-cursor", withBearer(token)); bad.StatusCode != http.StatusBadRequest {
			t.Errorf("%s with a cursor it did not issue = %d, want 400", tc.path, bad.StatusCode)
		}
	}
	// The overview's "open tunnels" is a count, which a page cannot give.
	if body := decode(t, h.get(t, PathPrefix+"me/connections?limit=1", withBearer(token))); body["total"] != float64(3) {
		t.Errorf("me/connections total = %v, want 3", body["total"])
	}
}
