package client

import (
	"context"
	"errors"
	"sync"

	wire "github.com/developers-homelab/qalum/pkg/protocol"
)

// flow.go is the client half of per-stream flow control (CD-125, LIM-003).
//
// On protocol 3 each session has a window in each direction. The client sends
// at most wire.StreamWindow bytes of a response the server has not yet passed
// to its caller, and waits for the server's window frames before sending
// more; a session that waits holds up no other. Without it the server had
// only one answer for a caller slower than the tunnel -- end the response once
// it was 8 MiB behind -- and a big download through any proxy that does not
// buffer whole responses broke part way.
//
// The other direction is the request body the server streams in. It used to
// be written into the application's pipe on the channel's read loop, so an
// application slow to read one upload stalled every other request on the
// tunnel. On protocol 3 each body is fed by its own goroutine, and the client
// returns credit as the application takes the bytes. Protocol 2 keeps both
// the old ways: its server neither sends nor expects window frames.

// errSessionGone is acquire's answer for a session that ended while waiting.
var errSessionGone = errors.New("client: the session ended")

// sendWindow is how much more of one session's body the client may send.
type sendWindow struct {
	mu     sync.Mutex
	cond   *sync.Cond
	avail  int64
	closed bool
}

// openWindow gives a session its window. Called on the read loop as the req
// frame arrives, so no credit for the session can come before it.
func (t *Tunnel) openWindow(sid string) {
	if !t.flow {
		return
	}
	w := &sendWindow{avail: wire.StreamWindow}
	w.cond = sync.NewCond(&w.mu)
	t.windowsMu.Lock()
	if t.windows == nil {
		t.windows = map[string]*sendWindow{}
	}
	t.windows[sid] = w
	t.windowsMu.Unlock()
}

// closeWindow ends a session's window and wakes a sender waiting on it.
func (t *Tunnel) closeWindow(sid string) {
	t.windowsMu.Lock()
	w := t.windows[sid]
	delete(t.windows, sid)
	t.windowsMu.Unlock()
	if w == nil {
		return
	}
	w.mu.Lock()
	w.closed = true
	w.mu.Unlock()
	w.cond.Broadcast()
}

// credit adds what a window frame from the server returned.
func (t *Tunnel) credit(sid string, n int64) {
	if n <= 0 {
		return
	}
	t.windowsMu.Lock()
	w := t.windows[sid]
	t.windowsMu.Unlock()
	if w == nil {
		return
	}
	w.mu.Lock()
	w.avail += n
	w.mu.Unlock()
	w.cond.Broadcast()
}

// acquire waits until n more body bytes may be sent on sid, and takes them
// from its window. Without flow control it returns at once.
func (t *Tunnel) acquire(ctx context.Context, sid string, n int) error {
	if !t.flow || n <= 0 {
		return nil
	}
	t.windowsMu.Lock()
	w := t.windows[sid]
	t.windowsMu.Unlock()
	if w == nil {
		return errSessionGone
	}
	wake := context.AfterFunc(ctx, func() {
		w.mu.Lock()
		w.cond.Broadcast()
		w.mu.Unlock()
	})
	defer wake()
	w.mu.Lock()
	defer w.mu.Unlock()
	for w.avail < int64(n) && !w.closed && ctx.Err() == nil {
		w.cond.Wait()
	}
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case w.closed:
		return errSessionGone
	}
	w.avail -= int64(n)
	return nil
}

// bodyQueue is one session's request body on its way to the application, on
// protocol 3. The server keeps within the window, so it never holds more than
// that; twice the window is a server that does not, and the body is failed.
type bodyQueue struct {
	mu     sync.Mutex
	cond   *sync.Cond
	chunks [][]byte
	bytes  int
	end    bool
	done   bool
}

func newBodyQueue() *bodyQueue {
	q := &bodyQueue{}
	q.cond = sync.NewCond(&q.mu)
	return q
}

// push queues a chunk and, with end, the end of the body. It reports false
// when the server has sent past its window.
func (q *bodyQueue) push(chunk []byte, end bool) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.done {
		return true
	}
	if len(chunk) > 0 {
		q.chunks = append(q.chunks, chunk)
		q.bytes += len(chunk)
	}
	q.end = q.end || end
	q.cond.Signal()
	return q.bytes <= 2*wire.StreamWindow
}

// pop waits for the next chunk; end says the body is over once it is
// written, and ok false that the body was given up on.
func (q *bodyQueue) pop() (chunk []byte, end, ok bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.chunks) == 0 && !q.end && !q.done {
		q.cond.Wait()
	}
	if q.done {
		return nil, false, false
	}
	if len(q.chunks) > 0 {
		chunk = q.chunks[0]
		q.chunks = q.chunks[1:]
		q.bytes -= len(chunk)
	}
	return chunk, q.end && len(q.chunks) == 0, true
}

// finish gives the body up: what is still queued goes, and the feeder stops.
func (q *bodyQueue) finish() {
	q.mu.Lock()
	q.done = true
	q.chunks = nil
	q.bytes = 0
	q.mu.Unlock()
	q.cond.Broadcast()
}

// feedBody writes one session's queued request body into the application's
// pipe in order, returning credit to the server as the application takes it.
// The write returns only once the application has read the bytes, so the
// credit is for bytes that really left.
func (t *Tunnel) feedBody(sid string, rb *requestBody) {
	var unacked int64
	for {
		chunk, end, ok := rb.q.pop()
		if !ok {
			return
		}
		if len(chunk) > 0 {
			if _, err := rb.pw.Write(chunk); err != nil {
				rb.q.finish()
				return
			}
			unacked += int64(len(chunk))
			if unacked >= wire.WindowGrant {
				_ = t.sendFrame(wire.Frame{T: wire.TypeWindow, SID: sid, Window: unacked})
				unacked = 0
			}
		}
		if end {
			_ = rb.pw.Close()
			rb.q.finish()
			return
		}
	}
}

// closeBody ends a request body's pipe: failed when err is set, ended
// otherwise. On protocol 3 the feeder stops with it.
func (rb *requestBody) closeBody(err error) {
	if rb.q != nil {
		rb.q.finish()
	}
	if err != nil {
		_ = rb.pw.CloseWithError(err)
		return
	}
	_ = rb.pw.Close()
}
