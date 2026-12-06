package client

import (
	"net/http"
	"sync/atomic"

	wire "github.com/developers-homelab/qalum/pkg/protocol"
)

// MovingUpstream is a local upstream whose address can change while the tunnel
// stays open (CD-098): an automatic port follows the service to the
// port it restarted on, and stops forwarding while there is none.
//
// Every request reads it afresh, so a move takes effect on the next request
// and the public address never changes.
type MovingUpstream struct {
	base atomic.Pointer[string] // nil while paused
}

// NewMovingUpstream starts at u.
func NewMovingUpstream(u Upstream) *MovingUpstream {
	m := &MovingUpstream{}
	m.Move(u)
	return m
}

// Move sends the next request to u.
func (m *MovingUpstream) Move(u Upstream) {
	b := upstreamBase(u)
	m.base.Store(&b)
}

// Pause makes requests fail without reaching anything until the next Move.
// It is what keeps a port the service gave up from being forwarded
// to whatever takes it next.
func (m *MovingUpstream) Pause() { m.base.Store(nil) }

// Current reports where requests go, and false while paused.
func (m *MovingUpstream) Current() (string, bool) {
	if p := m.base.Load(); p != nil {
		return *p, true
	}
	return "", false
}

// unavailableBody is what a caller sees while the local service is not
// running: a moving upstream is paused, or nothing listens where the
// connection forwards.
const unavailableBody = "qalum: the local service is not running; this address works again once it is back\n"

// answerUnavailable answers a request without forwarding it: 503, because
// the tunnel is there and the server behind it is coming back, which a 502
// for a broken upstream would not say.
func (t *Tunnel) answerUnavailable(sid string) {
	t.markAnswered(sid)
	_ = t.sendFrame(wire.Frame{T: wire.TypeResp, SID: sid, Status: http.StatusServiceUnavailable,
		H: map[string][]string{"Content-Type": {"text/plain; charset=utf-8"}, "Retry-After": {"2"}}})
	_ = t.sendFrame(wire.Frame{T: wire.TypeBody, SID: sid, Data: []byte(unavailableBody)})
	_ = t.sendFrame(wire.Frame{T: wire.TypeBody, SID: sid, End: true})
}

// answerNotListening answers a request the local service refused -- nothing
// listens at target -- as answerUnavailable does: it is not running, and the
// address works once it starts. A blank 502 read as the tunnel being broken.
// The caller is not told target, which is this machine's (ERR-004); the
// tunnel's log is, once per outage.
func (t *Tunnel) answerNotListening(sid, target string) {
	t.answerUnavailable(sid)
	if t.notListening.CompareAndSwap(false, true) && t.logger != nil {
		t.logger.Warn("nothing is listening on " + target +
			"; requests are answered 503 (the local service is not running) until it starts")
	}
}

// serviceAnswered marks the local service as answering again, so the next
// outage is logged.
func (t *Tunnel) serviceAnswered() {
	if t.notListening.CompareAndSwap(true, false) && t.logger != nil {
		t.logger.Info("the local service is answering again")
	}
}
