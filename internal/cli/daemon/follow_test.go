//go:build integration

package daemon

import (
	"context"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/localport"
)

// scriptedMachine is a machine a test describes: its listeners, and which
// processes have exited.
type scriptedMachine struct {
	mu     sync.Mutex
	ls     []localport.Listener
	exits  map[int]chan struct{}
	exited map[int]bool
}

func newScriptedMachine(ls ...localport.Listener) *scriptedMachine {
	return &scriptedMachine{ls: ls, exits: map[int]chan struct{}{}, exited: map[int]bool{}}
}

func (m *scriptedMachine) set(ls ...localport.Listener) {
	m.mu.Lock()
	m.ls = ls
	m.mu.Unlock()
}

// exit ends pid and takes its sockets with it.
func (m *scriptedMachine) exit(pid int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.exited[pid] = true
	if c, ok := m.exits[pid]; ok {
		close(c)
		delete(m.exits, pid)
	}
	kept := m.ls[:0]
	for _, l := range m.ls {
		if l.PID != pid {
			kept = append(kept, l)
		}
	}
	m.ls = kept
}

func (m *scriptedMachine) ports() LocalPorts {
	return LocalPorts{
		Every: 10 * time.Millisecond,
		List: func() ([]localport.Listener, error) {
			m.mu.Lock()
			defer m.mu.Unlock()
			return append([]localport.Listener(nil), m.ls...), nil
		},
		WaitExit: func(ctx context.Context, pid int) <-chan struct{} {
			m.mu.Lock()
			defer m.mu.Unlock()
			c := make(chan struct{})
			if m.exited[pid] {
				close(c)
				return c
			}
			m.exits[pid] = c
			return c
		},
	}
}

var loopback = netip.MustParseAddr("127.0.0.1")

// following starts a tunnel forwarding to the server found at port/pid, and
// its follower.
func following(t *testing.T, m *scriptedMachine, dir string, port, pid int) *tunnel {
	t.Helper()
	spec := testSpec("web")
	spec.ServiceHost, spec.ServicePort = "127.0.0.1", port
	spec.Auto = &AutoSpec{Dir: dir, PID: pid, Process: "node"}
	tn := newTunnel(*spec)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go tn.follow(ctx, m.ports())
	return tn
}

// eventually waits for cond, as the follower acts on its own clock.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("never: %s", what)
}

func localDirs(t *testing.T) (local, other string) {
	t.Helper()
	base := t.TempDir()
	local, other = filepath.Join(base, "local"), filepath.Join(base, "other")
	for _, d := range []string{local, other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return local, other
}

func forwardingTo(tn *tunnel) (string, bool) { return tn.moving.Current() }

func TestAFollowedServerThatExitsStopsForwardingAtOnce(t *testing.T) {
	// CD-098: the port is free the moment its server exits, and the next
	// process to take it is not the local's.
	local, other := localDirs(t)
	m := newScriptedMachine(localport.Listener{Port: 5174, Addr: loopback, PID: 200, Name: "node", Cwd: local})
	tn := following(t, m, local, 5174, 200)

	m.exit(200)
	m.set(localport.Listener{Port: 5174, Addr: loopback, PID: 100, Name: "node", Cwd: other}) // a service outside the root takes it
	eventually(t, "waiting after the exit", func() bool { return tn.info().Waiting })
	if _, ok := forwardingTo(tn); ok {
		t.Fatal("still forwarding after the server exited")
	}
	if i := tn.info(); i.Local != 0 || !i.LocalAuto {
		t.Errorf("ps row = %+v, want auto with no port while waiting", i)
	}
	time.Sleep(50 * time.Millisecond) // several ticks
	if base, ok := forwardingTo(tn); ok {
		t.Fatalf("forwarding to %s, which a service outside the root now holds", base)
	}
}

func TestAFollowedServerIsFollowedToItsNewPort(t *testing.T) {
	local, other := localDirs(t)
	m := newScriptedMachine(
		localport.Listener{Port: 5173, Addr: loopback, PID: 100, Name: "node", Cwd: other},
		localport.Listener{Port: 5174, Addr: loopback, PID: 200, Name: "node", Cwd: local},
	)
	tn := following(t, m, local, 5174, 200)
	m.exit(200)
	eventually(t, "waiting", func() bool { return tn.info().Waiting })

	// The dev server restarts; 5174 is free again but it lands on 5175.
	m.set(
		localport.Listener{Port: 5173, Addr: loopback, PID: 100, Name: "node", Cwd: other},
		localport.Listener{Port: 5175, Addr: loopback, PID: 300, Name: "node", Cwd: local},
	)
	eventually(t, "following to 5175", func() bool { i := tn.info(); return !i.Waiting && i.Local == 5175 })
	if base, ok := forwardingTo(tn); !ok || base != "http://127.0.0.1:5175" {
		t.Errorf("forwarding to %q, %v", base, ok)
	}
	if i := tn.info(); i.ServicePID != 300 {
		t.Errorf("pid = %d, want 300", i.ServicePID)
	}
	found := false
	for _, l := range tn.history() {
		found = found || strings.Contains(l.Text, "forwarding to 127.0.0.1:5175")
	}
	if !found {
		t.Errorf("no log line for the move: %+v", tn.history())
	}

	// And its next exit is watched too.
	m.exit(300)
	eventually(t, "waiting after the second exit", func() bool { return tn.info().Waiting })
}

func TestAFollowerNeverGuessesBetweenTwoServers(t *testing.T) {
	local, _ := localDirs(t)
	m := newScriptedMachine(localport.Listener{Port: 5174, Addr: loopback, PID: 200, Cwd: local})
	tn := following(t, m, local, 5174, 200)
	m.exit(200)
	m.set(
		localport.Listener{Port: 5175, Addr: loopback, PID: 300, Cwd: local},
		localport.Listener{Port: 9229, Addr: loopback, PID: 301, Cwd: local},
	)
	eventually(t, "waiting", func() bool { return tn.info().Waiting })
	time.Sleep(50 * time.Millisecond)
	if _, ok := forwardingTo(tn); ok || !tn.info().Waiting {
		t.Fatal("picked one of two servers with nobody to ask")
	}
}

func TestTheChosenServerIsKeptWhileItHoldsItsPort(t *testing.T) {
	// A server the user chose among several stays chosen while it is there.
	local, _ := localDirs(t)
	m := newScriptedMachine(
		localport.Listener{Port: 5174, Addr: loopback, PID: 200, Cwd: local},
		localport.Listener{Port: 9229, Addr: loopback, PID: 201, Cwd: local},
	)
	tn := following(t, m, local, 5174, 200)
	time.Sleep(50 * time.Millisecond)
	if base, ok := forwardingTo(tn); !ok || base != "http://127.0.0.1:5174" || tn.info().Waiting {
		t.Fatalf("forwarding to %q, %v; want the chosen 5174", base, ok)
	}
}

func TestAServerThatLetsGoOfItsPortIsNotForwardedToUntilItIsBack(t *testing.T) {
	// The process lives on but closes its listener: the port is no longer
	// known to be the local's, so forwarding pauses, and resumes when the
	// same server listens there again.
	local, other := localDirs(t)
	m := newScriptedMachine(localport.Listener{Port: 5174, Addr: loopback, PID: 200, Cwd: local})
	tn := following(t, m, local, 5174, 200)

	m.set(localport.Listener{Port: 5174, Addr: loopback, PID: 100, Cwd: other})
	eventually(t, "waiting", func() bool { return tn.info().Waiting })

	m.set(localport.Listener{Port: 5174, Addr: loopback, PID: 200, Cwd: local})
	eventually(t, "resumed", func() bool { return !tn.info().Waiting })
	if base, ok := forwardingTo(tn); !ok || base != "http://127.0.0.1:5174" {
		t.Errorf("forwarding to %q, %v", base, ok)
	}
}
