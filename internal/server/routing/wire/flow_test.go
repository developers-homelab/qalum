package wire

import (
	"context"
	"io"
	"testing"

	"github.com/developers-homelab/qalum/pkg/protocol"
)

// flow_test.go covers the server half of per-stream flow control (CD-125,
// LIM-003): this end sends within the client's window, and returns credit as
// the reader takes what the client sent.

func flowMux() (*Mux, *frameSink, *Stream) {
	sink := &frameSink{}
	m := NewMux(sink.write)
	m.EnableFlowControl()
	s := m.Open("s-1")
	m.Register(s)
	return m, sink, s
}

func TestWithoutFlowControlNothingWaits(t *testing.T) {
	// A protocol 2 client has no windows; this end sends as it always did.
	m := NewMux(func(Frame) error { return nil })
	s := m.Open("s-1")
	m.Register(s)
	t.Cleanup(func() { m.Unregister("s-1") })
	if err := s.Acquire(context.Background(), 10*protocol.StreamWindow); err != nil {
		t.Fatalf("Acquire without flow control = %v", err)
	}
}

func TestTheReaderReturnsCreditForWhatItTook(t *testing.T) {
	m, sink, s := flowMux()
	t.Cleanup(func() { m.Unregister("s-1") })
	chunk := make([]byte, 32<<10)
	const chunks = 96 // 3 MiB, within the client's window
	go func() {
		for i := 0; i < chunks; i++ {
			m.Deliver(Frame{T: TypeBody, SID: "s-1", Data: chunk})
		}
		m.Deliver(Frame{T: TypeBody, SID: "s-1", End: true})
	}()
	got, err := io.ReadAll(s.Body())
	if err != nil || len(got) != chunks*len(chunk) {
		t.Fatalf("read %d bytes: %v", len(got), err)
	}
	var credit int64
	for _, f := range sink.all() {
		if f.T == TypeWindow {
			if f.SID != "s-1" || f.Window < protocol.WindowGrant {
				t.Fatalf("window frame %+v: credit goes back a grant at a time", f)
			}
			credit += f.Window
		}
	}
	// Three whole grants were taken by the reader; the remainder waits for
	// the next, which a finished stream never needs.
	if credit != 3*protocol.WindowGrant {
		t.Fatalf("returned %d bytes of credit for %d taken", credit, chunks*len(chunk))
	}
}

func TestNoCreditIsReturnedWithoutFlowControl(t *testing.T) {
	sink := &frameSink{}
	m := NewMux(sink.write)
	s := m.Open("s-1")
	m.Register(s)
	t.Cleanup(func() { m.Unregister("s-1") })
	go func() {
		m.Deliver(Frame{T: TypeBody, SID: "s-1", Data: make([]byte, 2*protocol.WindowGrant)})
		m.Deliver(Frame{T: TypeBody, SID: "s-1", End: true})
	}()
	_, _ = io.ReadAll(s.Body())
	for _, f := range sink.all() {
		if f.T == TypeWindow {
			t.Fatalf("a protocol 2 client was sent %+v", f)
		}
	}
}
