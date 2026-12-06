//go:build integration

package client

import (
	wire "github.com/developers-homelab/qalum/pkg/protocol"
	"io"
	"testing"
	"time"
)

func TestFeedRequestBodyDropsAMalformedChunk(t *testing.T) {
	// A body frame whose base64 does not decode must not put garbage into the
	// stream; the chunk is skipped and the rest still arrives. io.Pipe is
	// synchronous, so the reader runs alongside the feed exactly as handleReq
	// does in production.
	tn := &Tunnel{}
	body := tn.openRequestBody(wire.Frame{SID: "s-1", Method: "POST"})

	got := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(body)
		got <- string(b)
	}()

	tn.feedRequestBody(wire.Frame{T: wire.TypeBody, SID: "s-1", B: "!!!not base64!!!"})
	tn.feedRequestBody(wire.Frame{T: wire.TypeBody, SID: "s-1", Data: []byte("good")})
	tn.feedRequestBody(wire.Frame{T: wire.TypeBody, SID: "s-1", End: true})

	select {
	case b := <-got:
		if b != "good" {
			t.Fatalf("body = %q, want only the decodable chunk", b)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the body stream never closed")
	}
}

func TestFeedRequestBodyStreamsChunksInOrder(t *testing.T) {
	// LIM-002 streams the body as it arrives; the pieces have to reassemble in
	// the order the server sent them.
	tn := &Tunnel{}
	body := tn.openRequestBody(wire.Frame{SID: "s-1", Method: "POST"})

	got := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(body)
		got <- string(b)
	}()

	for _, chunk := range []string{"one ", "two ", "three"} {
		tn.feedRequestBody(wire.Frame{T: wire.TypeBody, SID: "s-1", Data: []byte(chunk)})
	}
	tn.feedRequestBody(wire.Frame{T: wire.TypeBody, SID: "s-1", End: true})

	select {
	case b := <-got:
		if b != "one two three" {
			t.Fatalf("body = %q, want the chunks in order", b)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the body stream never closed")
	}
}

func TestDiscardRequestBodyReleasesThePipe(t *testing.T) {
	// When the round trip ends before the body is consumed, the feeding side
	// must not stay blocked on a write nobody will read.
	tn := &Tunnel{}
	body := tn.openRequestBody(wire.Frame{SID: "s-1", Method: "POST"})
	tn.discardRequestBody("s-1")

	done := make(chan struct{})
	go func() {
		_, _ = io.ReadAll(body)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the body pipe was not released")
	}
	tn.discardRequestBody("s-1") // idempotent
}

func TestFeedAfterDiscardIsDropped(t *testing.T) {
	// A late body frame for a session already torn down must not block the
	// read loop on a pipe nobody is draining.
	tn := &Tunnel{}
	_ = tn.openRequestBody(wire.Frame{SID: "s-1", Method: "POST"})
	tn.discardRequestBody("s-1")

	done := make(chan struct{})
	go func() {
		tn.feedRequestBody(wire.Frame{T: wire.TypeBody, SID: "s-1", Data: []byte("late")})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("a late body frame blocked the read loop")
	}
}
