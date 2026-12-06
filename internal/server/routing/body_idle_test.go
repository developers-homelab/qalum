package routing

import (
	"testing"
	"time"
)

// body_idle_test.go covers RequestBodyIdleTO: a caller that stops sending its
// body halfway is given up on, so that it cannot hold one of the tunnel's
// stream slots for as long as it keeps the connection open.
//
// LIM-004's timer starts when the body has gone into the tunnel, so it does not
// bound this caller. Behind Traefik with readTimeout 0 -- what
// reverse-proxy deployments require for long uploads -- measured, a caller that
// sent 10 of 100000 bytes held the tunnel's only slot for the 75 seconds it
// kept the connection open. These tests need a real server: the read deadline
// lives on the connection, which a ResponseRecorder does not have.

func idleTunnel(t *testing.T) (*DataPlane, *fakeMux) {
	t.Helper()
	dp, alloc, muxes := newDataPlane(t, time.Minute)
	if _, err := alloc.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	alloc.AttachChannel("demo", "cred-a", stubChannel{})
	m := newFakeMux()
	muxes["demo"] = m
	return dp, m
}
