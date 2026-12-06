//go:build integration

package wire

import (
	"testing"
	"time"
)

func TestDeliverResponseReachesTheWaitingStream(t *testing.T) {
	m, _ := newTestMux()
	s := m.Open("s-1")
	m.Register(s)

	m.Deliver(Frame{T: TypeResp, SID: "s-1", Status: 200, H: map[string][]string{"X-A": {"1"}}})

	select {
	case resp := <-s.Resp():
		if resp.Status != 200 || resp.Header().Get("X-A") != "1" {
			t.Fatalf("resp = %+v", resp)
		}
	case <-time.After(time.Second):
		t.Fatal("response frame never reached the stream")
	}
}

func TestSecondResponseFrameDoesNotBlockTheReadLoop(t *testing.T) {
	// The response channel holds one frame. A duplicate resp — a misbehaving
	// or malicious client — must be dropped rather than stalling delivery for
	// every other stream on the channel.
	m, _ := newTestMux()
	s := m.Open("s-1")
	m.Register(s)

	done := make(chan struct{})
	go func() {
		m.Deliver(Frame{T: TypeResp, SID: "s-1", Status: 200})
		m.Deliver(Frame{T: TypeResp, SID: "s-1", Status: 500})
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("a duplicate response frame blocked the read loop")
	}
	if resp := <-s.Resp(); resp.Status != 200 {
		t.Fatalf("status = %d, want the first response (200)", resp.Status)
	}
}
