package daemon

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/localport"
)

// follow.go keeps an automatic port true for as long as its tunnel lives
// (CD-098). The CLI found the service once, when it connected; the
// server may stop, restart, or come back on another port, and the tunnel's
// public address must not change for any of that.
//
// Two rules, in this order:
//
//   - The moment the server forwarded to exits, forwarding stops: requests are
//     answered 503 without reaching any port. The port it held is free from
//     that moment, and whatever takes it next is not the service --
//     often it is exactly the other service the dev server moved away from.
//   - Every LocalPorts.Every, the candidate rule (CD-095) is applied again.
//     The server forwarded to, still on its port, is kept, even when others
//     have appeared: it is the one the user chose. Otherwise exactly one
//     candidate is moved to; none, or several, leaves the tunnel waiting --
//     nobody is there to ask which.
//
// A server that closes its listener without exiting, with another process
// taking the port inside one interval, is forwarded to for at most that
// interval. That is the residue CD-098 accepts; a fixed port has it forever.

// LocalPorts is how an automatic port is watched. Tests replace it.
type LocalPorts struct {
	List     func() ([]localport.Listener, error)
	WaitExit func(context.Context, int) <-chan struct{}
	Every    time.Duration
}

// DefaultLocalPorts watches this machine, once a second.
func DefaultLocalPorts() LocalPorts {
	return LocalPorts{List: localport.List, WaitExit: localport.WaitExit, Every: time.Second}
}

func (t *tunnel) follow(ctx context.Context, lp LocalPorts) {
	a := t.spec.Auto
	t.mu.Lock()
	host, port, pid, proc := t.autoHost, t.autoPort, t.autoPID, t.autoProc
	t.mu.Unlock()

	var w exitWatch
	defer w.stop()
	exited := w.start(ctx, lp, pid)

	tick := time.NewTicker(lp.Every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.done:
			return
		case <-exited:
			exited = nil // a closed channel would fire on every turn
			if t.pause() {
				t.appendLog(fmt.Sprintf("pid %d (%s) exited; not forwarding until a server started in %s is listening", pid, proc, a.Dir))
			}
			pid = 0
		case <-tick.C:
			ls, err := lp.List()
			if err != nil {
				continue // nothing learned; the exit watch still guards the port
			}
			if pid != 0 && localport.Owned(ls, port, pid) {
				// The server forwarded to is on its port: kept, and resumed if
				// it had briefly let go of it.
				if t.moveTo(localport.Candidate{Port: port, Host: host, PID: pid, Name: proc}) {
					t.appendLog(fmt.Sprintf("forwarding to %s again (pid %d %s)", net.JoinHostPort(host, strconv.Itoa(port)), pid, proc))
				}
				continue
			}
			r := localport.Select(ls, a.Dir, a.PortMin, a.PortMax)
			if len(r.Candidates) != 1 {
				if t.pause() {
					t.appendLog(waitingReason(a.Dir, r))
				}
				continue
			}
			c := r.Candidates[0]
			if !t.moveTo(c) {
				continue
			}
			t.appendLog(fmt.Sprintf("forwarding to %s (pid %d %s)", net.JoinHostPort(c.Host, strconv.Itoa(c.Port)), c.PID, c.Name))
			if c.PID != pid {
				exited = w.start(ctx, lp, c.PID)
			}
			host, port, pid, proc = c.Host, c.Port, c.PID, c.Name
		}
	}
}

// exitWatch is the one process follow waits on; starting another stops the
// wait on the previous one.
type exitWatch struct{ cancel context.CancelFunc }

func (w *exitWatch) start(ctx context.Context, lp LocalPorts, pid int) <-chan struct{} {
	w.stop()
	watch, cancel := context.WithCancel(ctx)
	w.cancel = cancel
	return lp.WaitExit(watch, pid)
}

func (w *exitWatch) stop() {
	if w.cancel != nil {
		w.cancel()
	}
}

// waitingReason is the log line for a tunnel that has stopped forwarding
// without a server exiting under it.
func waitingReason(dir string, r localport.Result) string {
	if len(r.Candidates) == 0 {
		return "no server started in " + dir + " is listening; not forwarding until one is"
	}
	ports := ""
	for i, c := range r.Candidates {
		if i > 0 {
			ports += ", "
		}
		ports += strconv.Itoa(c.Port)
	}
	return "servers started in " + dir + " listen on " + ports + "; not forwarding until only one does, or reconnect to choose"
}

// pause stops forwarding, reporting whether it was forwarding before.
func (t *tunnel) pause() (changed bool) {
	defer func() {
		if changed {
			t.changed()
		}
	}()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.waiting {
		return false
	}
	t.waiting = true
	t.moving.Pause()
	return true
}

// moveTo forwards to c, reporting whether anything changed.
func (t *tunnel) moveTo(c localport.Candidate) (changed bool) {
	defer func() {
		if changed {
			t.changed()
		}
	}()
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.waiting && t.autoPort == c.Port && t.autoPID == c.PID && t.autoHost == c.Host {
		return false
	}
	t.autoHost, t.autoPort, t.autoPID, t.autoProc, t.waiting = c.Host, c.Port, c.PID, c.Name, false
	t.moving.Move(t.upstream(c.Host, c.Port))
	return true
}
