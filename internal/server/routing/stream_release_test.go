package routing

import (
	"net/http"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/server/routing/wire"
)

// stream_release_test.go: a stream is dropped from its channel's mux when the
// exchange ends.
//
// Nothing ever unregistered one. Every request left its stream in the mux for
// the life of the channel, and a stream whose application answered after the
// caller had been given up on (504) kept its pump goroutine blocked writing
// into a pipe nobody would read again. These go through the production chain
// -- ChannelMux, with and without the stream limit, over a prefixMux -- because
// the release is that chain's job.

// scriptedChannel is a channel's mux whose client answers each request with
// answer, or never when answer is nil.
func scriptedChannel(t *testing.T, maxStreams int, answer func(m *wire.Mux, sid string)) (*DataPlane, *wire.Mux) {
	t.Helper()
	dp, alloc, _ := newDataPlane(t, time.Minute)
	if _, err := alloc.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	alloc.AttachChannel("demo", "cred-a", stubChannel{})
	var m *wire.Mux
	m = wire.NewMux(func(f wire.Frame) error {
		if f.T == wire.TypeReq && answer != nil {
			go answer(m, f.SID)
		}
		return nil
	})
	channels := NewChannelMux()
	channels.MaxStreamsPerTunnel = maxStreams
	channels.Set("demo", NewPrefixMux(m))
	dp.MuxFor = channels.MuxFor
	return dp, m
}

func answer200(m *wire.Mux, sid string) {
	m.Deliver(wire.Frame{T: wire.TypeResp, SID: sid, Status: http.StatusOK, H: map[string][]string{}})
	m.Deliver(wire.Frame{T: wire.TypeBody, SID: sid, Data: []byte("ok")})
	m.Deliver(wire.Frame{T: wire.TypeBody, SID: sid, End: true})
}

func TestAFinishedExchangeLeavesNoStreamBehind(t *testing.T) {
	for name, max := range map[string]int{"with a stream limit": 4, "without one": 0} {
		t.Run(name, func(t *testing.T) {
			dp, m := scriptedChannel(t, max, answer200)
			for i := 0; i < 3; i++ {
				if rec := serve(dp, "demo", tunnelRequest()); rec.Code != http.StatusOK {
					t.Fatalf("status = %d", rec.Code)
				}
			}
			if n := m.Len(); n != 0 {
				t.Fatalf("%d streams still registered after 3 finished exchanges", n)
			}
		})
	}
}

func TestAnExchangeGivenUpOnLeavesNoStreamBehind(t *testing.T) {
	// The application answers only after the 504: its frames must find no
	// stream to block on.
	dp, m := scriptedChannel(t, 4, nil)
	dp.RespHeaderTO = 50 * time.Millisecond
	if rec := serve(dp, "demo", tunnelRequest()); rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("status = %d, want 504", rec.Code)
	}
	if n := m.Len(); n != 0 {
		t.Fatalf("%d streams still registered after the exchange was given up on", n)
	}
}
