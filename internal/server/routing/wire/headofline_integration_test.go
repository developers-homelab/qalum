//go:build integration

package wire

import (
	"io"
	"testing"
	"time"
)

// headofline_test.go pins the defect this multiplexer used to have: a single
// slow reader stalled every other request on the same tunnel.
//
// Deliver used to write straight into the stream's pipe, and a pipe write
// blocks until somebody reads. The connection has one read loop for the whole
// tunnel, so the blocked write held up delivery for every other stream on it.
// It is invisible under any test with one request in flight, which is why it
// shipped.

func TestASlowReaderDoesNotStallTheOtherStreams(t *testing.T) {
	m := NewMux(func(Frame) error { return nil })

	// One stream nobody is reading from, and one somebody is.
	slow := m.Open("slow")
	m.Register(slow)
	fast := m.Open("fast")
	m.Register(fast)
	t.Cleanup(func() { m.Unregister("slow"); m.Unregister("fast") })

	// Fill the slow stream. None of this can go anywhere: there is no reader.
	for i := 0; i < 4; i++ {
		m.Deliver(Frame{T: TypeBody, SID: "slow", Data: make([]byte, 1024)})
	}

	// The other stream must still be served. If Deliver blocked on the slow
	// stream, this call would never return and the test would time out.
	delivered := make(chan struct{})
	go func() {
		m.Deliver(Frame{T: TypeBody, SID: "fast", Data: []byte("hello")})
		m.Deliver(Frame{T: TypeBody, SID: "fast", End: true})
		close(delivered)
	}()

	select {
	case <-delivered:
	case <-time.After(5 * time.Second):
		t.Fatal("delivery to a second stream was blocked by a stream nobody was reading")
	}

	got, err := io.ReadAll(fast.Body())
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if string(got) != "hello" {
		t.Fatalf("the second stream received %q, want hello", got)
	}
}

func TestAStreamThatIsAWholeBudgetBehindIsEnded(t *testing.T) {
	// The other half of the trade. A consumer that has genuinely stopped
	// cannot be allowed to accumulate without limit, so past the budget the
	// stream ends -- a failure its own caller sees, rather than one that
	// everybody else on the tunnel pays for.
	m := NewMux(func(Frame) error { return nil })
	s := m.Open("stuck")
	m.Register(s)
	t.Cleanup(func() { m.Unregister("stuck") })

	chunk := make([]byte, 64<<10)
	// Enough to pass the budget several times over, and nobody reading.
	for i := 0; i < (StreamQueueBytes/len(chunk))+8; i++ {
		m.Deliver(Frame{T: TypeBody, SID: "stuck", Data: chunk})
	}

	// Reading now yields whatever was queued and then an error: the stream was
	// ended rather than left to grow.
	done := make(chan error, 1)
	go func() {
		_, err := io.ReadAll(s.Body())
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("a stream that outran its budget ended cleanly; the reader cannot tell it lost data")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stuck stream was neither served nor ended")
	}
}
