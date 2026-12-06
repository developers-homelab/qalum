package daemon

import (
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/devicekey"
)

func TestBackoffGrowsAndIsCapped(t *testing.T) {
	// CLI-002 RECOMMENDS initial 1s, factor 2, cap 60s, full jitter. Full
	// jitter means the wait is uniform over [0, ceiling), so the assertion is
	// on the ceiling: no single draw may exceed it.
	for attempt, wantCeiling := range map[int]time.Duration{
		0: 1 * time.Second,
		1: 2 * time.Second,
		2: 4 * time.Second,
		6: 60 * time.Second,
		9: 60 * time.Second,
	} {
		for i := 0; i < 200; i++ {
			got := backoffFor(attempt)
			if got < 0 || got > wantCeiling {
				t.Fatalf("backoffFor(%d) = %v, want within [0, %v]", attempt, got, wantCeiling)
			}
		}
	}
}

func TestBackoffIsJitteredRatherThanFixed(t *testing.T) {
	// Full jitter is not decoration: without it every client that lost the
	// same server retries in lockstep and arrives together, which is what
	// turns one outage into a thundering herd on recovery.
	seen := map[time.Duration]bool{}
	for i := 0; i < 200; i++ {
		seen[backoffFor(4)] = true
	}
	if len(seen) < 10 {
		t.Fatalf("backoffFor(4) produced %d distinct values over 200 draws, want jitter", len(seen))
	}
}

// --- AUTH-002: the device key a reconnect presents ---------------------------

func TestAReconnectPresentsTheKeyALaterLoginWrote(t *testing.T) {
	// A `login` while a tunnel runs replaces the key file. A reconnect has to
	// present the id and the private half of one key pair: the id the tunnel
	// started with, signed by the new key, verifies against nothing, and the
	// server refuses it as a bad credential -- terminal, so the tunnel stopped
	// for good at its next reconnect.
	dir := t.TempDir()
	store := devicekey.NewStore(dir)
	first := approvedKey(t, store, "srv", "k1")
	tun := newTunnel(TunnelSpec{Name: "demo", Server: "srv", DeviceKeyID: first.KeyID, KeyDir: dir})
	second := approvedKey(t, store, "srv", "k2")

	auth := tun.deviceKeyAuth()
	if auth == nil {
		t.Fatal("no device key was presented after the key file was replaced")
	}
	if auth.KeyID != second.KeyID {
		t.Fatalf("key id = %q, want %q: the id must belong to the private key read with it", auth.KeyID, second.KeyID)
	}
	pub, _, err := second.Pair()
	if err != nil {
		t.Fatal(err)
	}
	if !pub.Equal(auth.PrivateKey.Public()) {
		t.Fatal("the private key presented is not the one the key file holds")
	}
	if !logged(tun, first.KeyID, second.KeyID) {
		t.Errorf("no log line names the replaced key %q and its replacement %q", first.KeyID, second.KeyID)
	}
}

func TestAnUnapprovedKeyFileIsNotPresented(t *testing.T) {
	// A key file without an id authenticates nothing; presenting its private
	// key under the id the tunnel started with fails as a bad signature.
	dir := t.TempDir()
	store := devicekey.NewStore(dir)
	first := approvedKey(t, store, "srv", "k1")
	tun := newTunnel(TunnelSpec{Name: "demo", Server: "srv", DeviceKeyID: first.KeyID, KeyDir: dir})
	if _, err := store.Generate("srv"); err != nil {
		t.Fatal(err)
	}
	if auth := tun.deviceKeyAuth(); auth != nil {
		t.Fatalf("an unapproved key file was presented as %q", auth.KeyID)
	}
}

func approvedKey(t *testing.T, store *devicekey.Store, server, id string) *devicekey.Key {
	t.Helper()
	key, err := devicekey.NewKey(server)
	if err != nil {
		t.Fatal(err)
	}
	key.KeyID = id
	if err := store.Save(key); err != nil {
		t.Fatal(err)
	}
	return key
}

// logged reports whether one of the tunnel's log lines contains every part.
func logged(tun *tunnel, parts ...string) bool {
	tun.logMu.Lock()
	defer tun.logMu.Unlock()
	for _, l := range tun.logs {
		all := true
		for _, p := range parts {
			all = all && strings.Contains(l.Text, p)
		}
		if all {
			return true
		}
	}
	return false
}
