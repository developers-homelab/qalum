package wire

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/developers-homelab/qalum/pkg/protocol"
)

// wire_test.go covers the minimal multiplexed-stream protocol: frame
// round-tripping, body chunk encoding, and stream routing through the Mux.

// --- frames ---

func TestEncodeDecodeRoundTripsEveryField(t *testing.T) {
	want := Frame{
		T:            TypeReq,
		SID:          "s-1",
		Method:       "POST",
		Path:         "/api/items",
		Query:        "page=2",
		Status:       201,
		H:            map[string][]string{"Content-Type": {"application/json"}},
		B:            protocol.EncodeBodyB64([]byte("payload")),
		End:          true,
		Reason:       "upstream refused",
		Prefix:       "demo",
		Allocated:    "demo-a7f3",
		Mode:         "ephemeral",
		AcceptRandom: true,
	}
	raw, err := protocol.Encode(want)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	got, err := protocol.Decode(raw)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if !mapsEqual(got.H, want.H) {
		t.Fatalf("headers = %v, want %v", got.H, want.H)
	}
	reEncoded, err := protocol.Encode(got)
	if err != nil {
		t.Fatalf("re-Encode: %v", err)
	}
	if !bytes.Equal(raw, reEncoded) {
		t.Fatalf("round trip mismatch:\n got %s\nwant %s", reEncoded, raw)
	}
}

func TestEncodeOmitsEmptyOptionalFields(t *testing.T) {
	// The wire carries one frame per body chunk, so empty fields are pure
	// overhead on every chunk.
	raw, err := protocol.Encode(Frame{T: TypeBody, SID: "s-1"})
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	for _, field := range []string{"method", "path", "query", "status", "h", "b", "end", "reason"} {
		if strings.Contains(string(raw), `"`+field+`"`) {
			t.Errorf("empty field %q present in %s", field, raw)
		}
	}
}

func TestDecodeRejectsMalformedJSON(t *testing.T) {
	for _, bad := range []string{"", "{", "not json", `{"t":`} {
		if _, err := protocol.Decode([]byte(bad)); err == nil {
			t.Errorf("Decode(%q) accepted malformed input", bad)
		}
	}
}

func TestDecodeUnknownFrameTypeIsCarriedThrough(t *testing.T) {
	// An unknown type must decode without error so the receiver can ignore it
	// rather than tearing down the channel on a forward-compatible frame.
	f, err := protocol.Decode([]byte(`{"t":"future","sid":"s-1"}`))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if f.T != FrameType("future") {
		t.Fatalf("type = %q, want future", f.T)
	}
}

func TestFrameTypeConstantsAreDistinct(t *testing.T) {
	seen := map[FrameType]bool{}
	for _, ft := range []FrameType{TypeReq, TypeResp, TypeBody, TypeErr, TypeRegister, TypeAlloc} {
		if seen[ft] {
			t.Fatalf("duplicate frame type %q", ft)
		}
		seen[ft] = true
	}
}

// --- Mux routing ---

func newTestMux() (*Mux, *frameSink) {
	sink := &frameSink{}
	return NewMux(sink.write), sink
}

type frameSink struct {
	mu     sync.Mutex
	frames []Frame
	err    error
}

func (s *frameSink) write(f Frame) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	// Data is the sender's buffer, lent for the call (Send).
	f.Data = append([]byte(nil), f.Data...)
	s.frames = append(s.frames, f)
	return nil
}

func (s *frameSink) all() []Frame {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Frame(nil), s.frames...)
}

func TestSendWritesThroughToTheTransport(t *testing.T) {
	m, sink := newTestMux()
	if err := m.Send(Frame{T: TypeReq, SID: "s-1", Method: "GET"}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	got := sink.all()
	if len(got) != 1 || got[0].SID != "s-1" {
		t.Fatalf("frames = %+v, want one req for s-1", got)
	}
}

func TestSendPropagatesTransportError(t *testing.T) {
	// A dead Control Channel must surface to the caller so the request can be
	// failed rather than hanging.
	sink := &frameSink{err: errors.New("channel closed")}
	m := NewMux(sink.write)
	if err := m.Send(Frame{T: TypeReq, SID: "s-1"}); err == nil {
		t.Fatal("Send swallowed a transport error")
	}
}

func TestDeliverBodyStreamsToTheReader(t *testing.T) {
	m, _ := newTestMux()
	s := m.Open("s-1")
	m.Register(s)

	go func() {
		m.Deliver(Frame{T: TypeBody, SID: "s-1", Data: []byte("chunk-one ")})
		m.Deliver(Frame{T: TypeBody, SID: "s-1", Data: []byte("chunk-two")})
		m.Deliver(Frame{T: TypeBody, SID: "s-1", End: true})
	}()

	got, err := io.ReadAll(s.Body())
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if string(got) != "chunk-one chunk-two" {
		t.Fatalf("body = %q", got)
	}
}

func TestDeliverEndClosesTheBodyWithEOF(t *testing.T) {
	m, _ := newTestMux()
	s := m.Open("s-1")
	m.Register(s)

	go m.Deliver(Frame{T: TypeBody, SID: "s-1", End: true})

	buf := make([]byte, 8)
	if _, err := s.Body().Read(buf); !errors.Is(err, io.EOF) {
		t.Fatalf("Read = %v, want io.EOF", err)
	}
}

func TestDeliverErrFrameFailsTheStreamAbnormally(t *testing.T) {
	// ERR-006: a failure after headers must terminate the stream abnormally,
	// not look like a clean end of body.
	m, _ := newTestMux()
	s := m.Open("s-1")
	m.Register(s)

	go m.Deliver(Frame{T: TypeErr, SID: "s-1", Status: 502, Reason: "upstream refused"})

	buf := make([]byte, 8)
	_, err := s.Body().Read(buf)
	if err == nil {
		t.Fatal("stream read succeeded after an err frame")
	}
	if errors.Is(err, io.EOF) {
		t.Fatal("err frame ended the body cleanly; a truncated response would read as complete")
	}
}

func TestDeliverToUnknownStreamIsDropped(t *testing.T) {
	// A frame for a stream that has already been torn down must not panic or
	// block the read loop.
	m, _ := newTestMux()
	m.Deliver(Frame{T: TypeResp, SID: "no-such-stream", Status: 200})
	m.Deliver(Frame{T: TypeBody, SID: "no-such-stream", Data: []byte("x")})
	m.Deliver(Frame{T: TypeErr, SID: "no-such-stream"})
}

func TestDeliverRoutesToTheCorrectStream(t *testing.T) {
	// Multiplexing is the point: one stream's body must not surface on another.
	m, _ := newTestMux()
	a, b := m.Open("s-a"), m.Open("s-b")
	m.Register(a)
	m.Register(b)

	go func() {
		m.Deliver(Frame{T: TypeBody, SID: "s-a", Data: []byte("for-a"), End: true})
	}()
	go func() {
		m.Deliver(Frame{T: TypeBody, SID: "s-b", Data: []byte("for-b"), End: true})
	}()

	gotA, err := io.ReadAll(a.Body())
	if err != nil {
		t.Fatalf("read a: %v", err)
	}
	gotB, err := io.ReadAll(b.Body())
	if err != nil {
		t.Fatalf("read b: %v", err)
	}
	if string(gotA) != "for-a" || string(gotB) != "for-b" {
		t.Fatalf("a=%q b=%q, want for-a/for-b", gotA, gotB)
	}
}

func TestUnregisterClosesTheStream(t *testing.T) {
	m, _ := newTestMux()
	s := m.Open("s-1")
	m.Register(s)
	m.Unregister("s-1")

	buf := make([]byte, 8)
	if _, err := s.Body().Read(buf); err == nil {
		t.Fatal("stream still readable after Unregister")
	}
	// Subsequent frames for the stream must be dropped, not delivered.
	m.Deliver(Frame{T: TypeBody, SID: "s-1", Data: []byte("late")})
}

func TestUnregisterUnknownStreamIsSafe(t *testing.T) {
	m, _ := newTestMux()
	m.Unregister("no-such-stream")
}

func TestUnregisterIsIdempotent(t *testing.T) {
	m, _ := newTestMux()
	s := m.Open("s-1")
	m.Register(s)
	m.Unregister("s-1")
	m.Unregister("s-1")
}

func TestOpenReturnsAnUnregisteredStream(t *testing.T) {
	// Open allocates; Register is what routes frames to it. A frame arriving
	// before Register must be dropped rather than delivered.
	m, _ := newTestMux()
	s := m.Open("s-1")
	m.Deliver(Frame{T: TypeResp, SID: "s-1", Status: 200})

	select {
	case f := <-s.Resp():
		t.Fatalf("unregistered stream received %+v", f)
	default:
	}
}

func TestOpenAssignsTheGivenID(t *testing.T) {
	m, _ := newTestMux()
	if got := m.Open("s-42"); got.ID != "s-42" {
		t.Fatalf("ID = %q, want s-42", got.ID)
	}
}

func TestMuxIsSafeUnderConcurrentUse(t *testing.T) {
	m, _ := newTestMux()
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sid := "s-" + itoa(i)
			s := m.Open(sid)
			m.Register(s)
			_ = m.Send(Frame{T: TypeReq, SID: sid})
			go m.Deliver(Frame{T: TypeBody, SID: sid, Data: []byte("x"), End: true})
			_, _ = io.ReadAll(s.Body())
			m.Unregister(sid)
		}(i)
	}
	wg.Wait()
}

func TestLargeBodyChunkSurvivesTheWire(t *testing.T) {
	// LIM-002: bodies stream in chunks without full buffering; a 32 KiB chunk
	// is the data plane's working size.
	m, _ := newTestMux()
	s := m.Open("s-1")
	m.Register(s)
	payload := bytes.Repeat([]byte("qalum"), 4096) // 32 KiB

	go func() {
		m.Deliver(Frame{T: TypeBody, SID: "s-1", Data: payload})
		m.Deliver(Frame{T: TypeBody, SID: "s-1", End: true})
	}()

	got, err := io.ReadAll(s.Body())
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("body altered: got %d bytes, want %d", len(got), len(payload))
	}
}

// --- helpers ---

func mapsEqual(a, b map[string][]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if !slices.Equal(b[k], v) {
			return false
		}
	}
	return true
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
