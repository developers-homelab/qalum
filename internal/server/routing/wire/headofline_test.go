package wire

import (
	"io"
	"testing"
)

func TestABulkTransferIsNotCutOff(t *testing.T) {
	// The first attempt at the fix bounded the queue by frame count, and a
	// count small enough to be a real bound truncated ordinary transfers. The
	// budget is bytes, and larger than any burst a keeping-up reader produces.
	m := NewMux(func(Frame) error { return nil })
	s := m.Open("bulk")
	m.Register(s)
	t.Cleanup(func() { m.Unregister("bulk") })

	const chunks = 64
	chunk := make([]byte, 64<<10)
	for i := range chunk {
		chunk[i] = byte(i)
	}
	go func() {
		for i := 0; i < chunks; i++ {
			m.Deliver(Frame{T: TypeBody, SID: "bulk", Data: chunk})
		}
		m.Deliver(Frame{T: TypeBody, SID: "bulk", End: true})
	}()

	got, err := io.ReadAll(s.Body())
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if len(got) != chunks*len(chunk) {
		t.Fatalf("received %d bytes, want %d: a bulk transfer was truncated",
			len(got), chunks*len(chunk))
	}
}

func TestAnEndFrameClosesTheStreamCleanly(t *testing.T) {
	m := NewMux(func(Frame) error { return nil })
	s := m.Open("s1")
	m.Register(s)
	t.Cleanup(func() { m.Unregister("s1") })

	go func() {
		m.Deliver(Frame{T: TypeBody, SID: "s1", Data: []byte("body")})
		m.Deliver(Frame{T: TypeBody, SID: "s1", End: true})
	}()

	got, err := io.ReadAll(s.Body())
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if string(got) != "body" {
		t.Fatalf("body = %q", got)
	}
}

func TestAnErrFrameEndsTheStreamAsAFailure(t *testing.T) {
	// ERR-006: an abnormal end has to be distinguishable from a clean one, or
	// a truncated response reads as a complete short one.
	m := NewMux(func(Frame) error { return nil })
	s := m.Open("s1")
	m.Register(s)
	t.Cleanup(func() { m.Unregister("s1") })

	go func() {
		m.Deliver(Frame{T: TypeBody, SID: "s1", Data: []byte("partial")})
		m.Deliver(Frame{T: TypeErr, SID: "s1"})
	}()

	if _, err := io.ReadAll(s.Body()); err == nil {
		t.Fatal("an err frame ended the stream cleanly")
	}
}

func TestDeliveringToAnUnknownStreamIsIgnored(t *testing.T) {
	m := NewMux(func(Frame) error { return nil })
	// Must not panic, and must not block.
	m.Deliver(Frame{T: TypeBody, SID: "nobody", Data: []byte("x")})
}
