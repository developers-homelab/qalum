// Package localport finds the port a server started under a local config's root is listening on
// (CD-095): the listening TCP sockets of this machine, who owns each, and
// where that owner was started.
//
// The evidence is the owner's working directory. A dev server started from
// the local config -- `npm run dev`, an IDE's run button, a task runner -- runs
// there, and a port it moved to because another server already held the one
// it wanted is still its own. Picking "whatever listens in a range" instead
// would pick exactly that other server, since its holding the port is why the
// dev server moved.
//
// Listing is per platform (list_*.go); choosing is Select, which does no
// listing of its own so its rules can be tested anywhere.
package localport

import (
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// ErrUnsupported is a platform this package cannot list sockets on.
var ErrUnsupported = errors.New("localport: finding listening ports is not supported on this system")

// Listener is one listening TCP socket.
type Listener struct {
	Port int
	// Addr is the address the socket is bound to.
	Addr netip.Addr
	// PID owns the socket; 0 when the owner could not be seen.
	PID int
	// Name is the owner's program name, for showing to a person.
	Name string
	// Cwd is the owner's working directory, empty when CwdErr says why not.
	Cwd    string
	CwdErr error
	// System is a process of the operating system itself, which is never a
	// service: it is not counted among those that could not be
	// inspected.
	System bool
}

// Candidate is a server Select found.
type Candidate struct {
	Port int
	// Host is the loopback address to forward to: 127.0.0.1 when the server
	// takes IPv4, ::1 when it listens on IPv6 only (CD-097).
	Host string
	PID  int
	Name string
	Cwd  string
}

// Result is what Select found.
type Result struct {
	// Candidates are the servers started in the directory, by port.
	Candidates []Candidate
	// Uninspected counts the listening processes whose working directory
	// could not be read -- another user's, or one running with more rights
	// than this one. One of them may be the server that was looked for, and a
	// "nothing is listening" that did not say so would send the user to start
	// a server that is already running.
	Uninspected int
}

// Select picks the listeners owned by processes started in dir or below,
// within min..max when max is non-zero (CD-095, CD-096). Only sockets this
// machine can reach over loopback count: one bound to another interface
// alone is not something a tunnel to 127.0.0.1 or ::1 would reach.
func Select(ls []Listener, dir string, min, max int) Result {
	var r Result
	type key struct{ port, pid int }
	found := map[key]*Candidate{}
	uninspected := map[int]bool{}
	m := newMatcher(dir)
	for _, l := range ls {
		if !l.Addr.IsLoopback() && !l.Addr.IsUnspecified() {
			continue
		}
		if max != 0 && (l.Port < min || l.Port > max) {
			continue
		}
		if l.Cwd == "" {
			if !l.System {
				uninspected[l.PID] = true
			}
			continue
		}
		if !m.within(l.Cwd) {
			continue
		}
		k := key{l.Port, l.PID}
		c, ok := found[k]
		if !ok {
			c = &Candidate{Port: l.Port, Host: "::1", PID: l.PID, Name: l.Name, Cwd: l.Cwd}
			found[k] = c
		}
		// A socket that takes IPv4 is reached at 127.0.0.1, as every other
		// tunnel is (CD-002); only an IPv6-only server needs ::1.
		if l.Addr.Unmap().Is4() {
			c.Host = "127.0.0.1"
		}
	}
	for _, c := range found {
		r.Candidates = append(r.Candidates, *c)
	}
	sort.Slice(r.Candidates, func(i, j int) bool {
		a, b := r.Candidates[i], r.Candidates[j]
		if a.Port != b.Port {
			return a.Port < b.Port
		}
		return a.PID < b.PID
	})
	r.Uninspected = len(uninspected)
	return r
}

// matcher answers "is this path dir or below it", the way the file system
// sees it rather than the way the strings are spelled. A Windows junction
// (C:\local configs reached as D:\local configs), a macOS /tmp that is /private/tmp, a
// short 8.3 name or a different letter case all name one directory in two
// spellings; comparing files catches every one of them.
type matcher struct {
	dir  string
	info os.FileInfo
}

func newMatcher(dir string) matcher {
	m := matcher{dir: filepath.Clean(dir)}
	m.info, _ = os.Stat(dir)
	return m
}

func (m matcher) within(path string) bool {
	p := filepath.Clean(path)
	if under(p, m.dir) {
		return true
	}
	if m.info == nil {
		return false
	}
	for {
		if info, err := os.Stat(p); err == nil && os.SameFile(info, m.info) {
			return true
		}
		parent := filepath.Dir(p)
		if parent == p {
			return false
		}
		p = parent
	}
}

// under is the spelling-only test: p is dir or below it.
func under(p, dir string) bool {
	eq := func(a, b string) bool { return a == b }
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		eq = strings.EqualFold
	}
	if eq(p, dir) {
		return true
	}
	prefix := dir
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	return len(p) > len(prefix) && eq(p[:len(prefix)], prefix)
}

// Owned reports whether pid still listens on port over loopback.
func Owned(ls []Listener, port, pid int) bool {
	for _, l := range ls {
		if l.Port == port && l.PID == pid && (l.Addr.IsLoopback() || l.Addr.IsUnspecified()) {
			return true
		}
	}
	return false
}
