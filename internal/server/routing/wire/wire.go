// Package wire carries the server-side stream multiplexer for the QALUM
// tunnel protocol. The frames themselves live in pkg/protocol, which is the
// only package both binaries may import (CD-070/CD-071); the Mux and Stream
// below are the server's own machinery and stay here.
package wire

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"sync/atomic"

	"github.com/developers-homelab/qalum/pkg/protocol"
)

// The frame vocabulary is protocol's. These aliases keep the server-side call
// sites reading as one package rather than two.
type (
	Frame     = protocol.Frame
	FrameType = protocol.FrameType
)

// Chunking and the read limit are protocol-level decisions; re-exported for
// the same reason as the types above.
const (
	MaxBodyChunk  = protocol.MaxBodyChunk
	MaxFrameBytes = protocol.MaxFrameBytes
)

const (
	TypeReq      = protocol.TypeReq
	TypeResp     = protocol.TypeResp
	TypeBody     = protocol.TypeBody
	TypeErr      = protocol.TypeErr
	TypeRegister = protocol.TypeRegister
	TypeAlloc    = protocol.TypeAlloc
	TypeWindow   = protocol.TypeWindow
)

// ReasonCancel tells the client the server has stopped serving an exchange.
const ReasonCancel = protocol.ReasonCancel

// HeaderFields re-exports protocol.HeaderFields: the header block a req frame
// carries, every value of every field.
func HeaderFields(h http.Header) map[string][]string { return protocol.HeaderFields(h) }

// Mux multiplexes streams over an io.Writer/io.Reader pipe. Each stream has a
// bidirectional byte pipe; the server reads frames and delivers bodies to the
// right stream's reader, and writes frames from the stream's writer.
type Mux struct {
	mu      sync.Mutex
	streams map[string]*Stream
	write   func(Frame) error
	// flow is per-stream flow control (CD-125), on for a protocol 3 client.
	flow atomic.Bool
}

// Stream is one multiplexed stream's read side (response body) and write side
// (request body). The server side reads req bodies from r and writes resp
// bodies to w.
//
// Body frames go through a queue of the stream's own rather than straight into
// the pipe. The pipe write blocks until the HTTP handler reads it, and the
// connection has one read loop for the whole tunnel -- so one slow client used
// to stall every other request on that tunnel. That is head-of-line blocking,
// and it is invisible under any test with a single request in flight.
type Stream struct {
	ID     string
	r      *io.PipeReader
	w      *io.PipeWriter
	respCh chan Frame // first resp frame (status + headers)

	mu      sync.Mutex
	cond    *sync.Cond
	queue   []Frame
	queued  int // bytes waiting for this stream's reader
	stopped bool

	// Flow control (CD-125), when the mux has it on. window is how many body
	// bytes this end may still send before the client returns credit, and
	// winCond wakes a sender waiting for it. unacked counts bytes the pump
	// has passed to the reader since credit was last returned; only the pump
	// touches it.
	m       *Mux
	window  int64
	winCond *sync.Cond
	unacked int64
}

// ErrStreamEnded is Acquire's answer for a stream that ended while waiting.
var ErrStreamEnded = errors.New("wire: the stream ended")

// StreamQueueBytes is how much of one stream's body may wait for its reader
// before the stream is cut off.
//
// A byte budget rather than a frame count: frames run from a few bytes to
// MaxBodyChunk, so a count bounds nothing in particular -- and a count small
// enough to be a real bound would cut off ordinary bulk transfers, which is
// how the first attempt at this failed. The budget is per in-flight request,
// and it is deliberately larger than any burst a keeping-up reader produces:
// what it catches is a consumer that has stopped, not one that is behind.
//
// With flow control (protocol 3, CD-125) a client keeps within its window,
// which is half this budget, so the budget only ever stops a client that does
// not: the backpressure LIM-003 asks for is the window. A protocol 2 client
// has no window, and for it the budget is all there is.
const StreamQueueBytes = 8 << 20

// EnableFlowControl turns on per-stream flow control for a channel whose
// client speaks protocol 3 or later (CD-125). Called once, after the
// handshake and before any stream opens.
func (m *Mux) EnableFlowControl() { m.flow.Store(true) }

func (m *Mux) flowControlled() bool { return m != nil && m.flow.Load() }

// Acquire waits until this end may send n more body bytes on the stream, and
// takes them from its window. A client that has not returned credit holds
// this stream up and no other one. Without flow control it returns at once.
// It fails when the stream ends or ctx is done first.
func (s *Stream) Acquire(ctx context.Context, n int) error {
	if n <= 0 || !s.m.flowControlled() {
		return nil
	}
	wake := context.AfterFunc(ctx, func() {
		s.mu.Lock()
		s.winCond.Broadcast()
		s.mu.Unlock()
	})
	defer wake()
	s.mu.Lock()
	defer s.mu.Unlock()
	for s.window < int64(n) && !s.stopped && ctx.Err() == nil {
		s.winCond.Wait()
	}
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case s.stopped:
		return ErrStreamEnded
	}
	s.window -= int64(n)
	return nil
}

// credit adds what a window frame returned.
func (s *Stream) credit(n int64) {
	if n <= 0 {
		return
	}
	s.mu.Lock()
	s.window += n
	s.mu.Unlock()
	s.winCond.Broadcast()
}

// Register associates a stream with the mux so incoming frames route to it.
func (m *Mux) Register(s *Stream) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.streams[s.ID] = s
}

// Unregister drops a stream.
func (m *Mux) Unregister(sid string) {
	m.mu.Lock()
	if s, ok := m.streams[sid]; ok {
		s.stop()
		_ = s.w.CloseWithError(io.EOF)
		_ = s.r.Close()
		delete(m.streams, sid)
	}
	m.mu.Unlock()
}

// enqueue adds a frame for this stream's reader. It never blocks: the caller
// is the connection's single read loop, and blocking it is the whole defect.
//
// It reports false when the stream is a whole budget behind, which is the
// caller's signal to end it. The alternative is to hold up every other request
// on the tunnel for a client that has stopped reading, and a broken stream is
// at least a failure its own caller sees.
func (s *Stream) enqueue(f Frame) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return true // already ended; dropping is correct
	}
	if s.queued > StreamQueueBytes {
		return false
	}
	s.queue = append(s.queue, f)
	s.queued += len(f.Data)
	s.cond.Signal()
	return true
}

// next waits for the next queued frame, and reports false once the stream is
// over.
func (s *Stream) next() (Frame, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for len(s.queue) == 0 && !s.stopped {
		s.cond.Wait()
	}
	if len(s.queue) == 0 {
		return Frame{}, false
	}
	f := s.queue[0]
	s.queue = s.queue[1:]
	s.queued -= len(f.Data)
	return f, true
}

// stop ends the stream and wakes the pump. Idempotent, because Unregister and
// a finishing pump both reach it.
func (s *Stream) stop() {
	s.mu.Lock()
	s.stopped = true
	s.queue = nil
	s.queued = 0
	s.mu.Unlock()
	s.cond.Broadcast()
	s.winCond.Broadcast()
}

// pump moves queued frames into the pipe. One goroutine per in-flight request
// -- the same order as the requests themselves -- and it is what keeps a slow
// reader off the connection's read loop.
func (s *Stream) pump() {
	for {
		f, ok := s.next()
		if !ok {
			return
		}
		switch f.T {
		case TypeBody:
			b := f.Data
			if len(b) > 0 {
				if _, err := s.w.Write(b); err != nil {
					// The reader is gone. What is still queued goes with it,
					// rather than parking this goroutine forever.
					s.stop()
					return
				}
				s.returnCredit(len(b))
			}
			if f.End {
				_ = s.w.CloseWithError(io.EOF)
				s.stop()
				return
			}
		case TypeErr:
			_ = s.w.CloseWithError(io.ErrUnexpectedEOF)
			s.stop()
			return
		}
	}
}

// returnCredit tells the client it may send more, once the pump has passed on
// a WindowGrant's worth: the write into the pipe returns only when the reader
// has taken the bytes, so what is returned is what really left (CD-125).
func (s *Stream) returnCredit(n int) {
	if !s.m.flowControlled() {
		return
	}
	s.unacked += int64(n)
	if s.unacked < protocol.WindowGrant {
		return
	}
	_ = s.m.write(Frame{T: TypeWindow, SID: s.ID, Window: s.unacked})
	s.unacked = 0
}

// NewMux builds a Mux that writes frames via write.
func NewMux(write func(Frame) error) *Mux {
	return &Mux{streams: map[string]*Stream{}, write: write}
}

// Open creates a new stream with the given id and returns it. The caller writes
// the req frame separately via Send.
func (m *Mux) Open(sid string) *Stream {
	pr, pw := io.Pipe()
	s := &Stream{ID: sid, r: pr, w: pw, respCh: make(chan Frame, 1), m: m, window: protocol.StreamWindow}
	s.cond = sync.NewCond(&s.mu)
	s.winCond = sync.NewCond(&s.mu)
	go s.pump()
	return s
}

// Deliver routes an incoming frame to the right stream.
func (m *Mux) Deliver(f Frame) {
	m.mu.Lock()
	s, ok := m.streams[f.SID]
	m.mu.Unlock()
	if !ok {
		return
	}
	switch f.T {
	case TypeResp:
		select {
		case s.respCh <- f:
		default:
		}
	case TypeBody, TypeErr:
		if !s.enqueue(f) {
			_ = s.w.CloseWithError(io.ErrUnexpectedEOF)
			s.stop()
		}
	case TypeWindow:
		s.credit(f.Window)
	}
}

// Send writes a frame out. It returns once the frame is on the wire, so a
// body chunk's Data may be reused as soon as it does.
func (m *Mux) Send(f Frame) error { return m.write(f) }

// Abort ends every registered stream as broken: the channel they ran over is
// gone, and a reader still waiting on one -- a response halfway through --
// would otherwise wait forever. What already arrived is read first; the
// failure comes after it, as an err frame from the client would.
func (m *Mux) Abort() {
	m.mu.Lock()
	streams := make([]*Stream, 0, len(m.streams))
	for _, s := range m.streams {
		streams = append(streams, s)
	}
	m.mu.Unlock()
	for _, s := range streams {
		if !s.enqueue(Frame{T: TypeErr, SID: s.ID}) {
			_ = s.w.CloseWithError(io.ErrUnexpectedEOF)
			s.stop()
		}
	}
}

// Len reports how many streams are registered.
func (m *Mux) Len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.streams)
}

// Resp returns the first resp frame (status + headers) for a stream.
func (s *Stream) Resp() <-chan Frame { return s.respCh }

// Body returns a reader for the stream's body (response body on the server
// side; request body on the client side, depending on context).
func (s *Stream) Body() io.Reader { return s.r }
