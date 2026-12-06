//go:build linux

package localport

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// List reads the listening sockets from /proc/net/tcp{,6}, finds each one's
// owner by the socket inode in /proc/<pid>/fd, and its working directory from
// /proc/<pid>/cwd.
//
// Only processes this user may look into can be matched; a socket whose owner
// cannot be seen is listed with no owner, and Select counts it as one it could
// not inspect.
func List() ([]Listener, error) {
	little := binary.NativeEndian.Uint16([]byte{1, 0}) == 1
	var sockets []procSocket
	for _, name := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		data, err := os.ReadFile(name)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue // no IPv6 in this kernel
			}
			return nil, err
		}
		sockets = append(sockets, parseProcNetTCP(data, little)...)
	}
	if len(sockets) == 0 {
		return nil, nil
	}
	want := map[uint64]bool{}
	for _, s := range sockets {
		want[s.Inode] = true
	}
	owner := ownersOf(want)

	out := make([]Listener, 0, len(sockets))
	cwds := map[int]Listener{}
	for _, s := range sockets {
		l := Listener{Port: s.Port, Addr: s.Addr, PID: owner[s.Inode]}
		if l.PID == 0 {
			l.CwdErr = errors.New("owner not visible")
		} else if seen, ok := cwds[l.PID]; ok {
			l.Name, l.Cwd, l.CwdErr = seen.Name, seen.Cwd, seen.CwdErr
		} else {
			dir := filepath.Join("/proc", strconv.Itoa(l.PID))
			l.Cwd, l.CwdErr = os.Readlink(filepath.Join(dir, "cwd"))
			if comm, err := os.ReadFile(filepath.Join(dir, "comm")); err == nil {
				l.Name = strings.TrimSpace(string(comm))
			}
			cwds[l.PID] = l
		}
		out = append(out, l)
	}
	return out, nil
}

// ownersOf maps socket inodes to the process holding each, by reading every
// visible process's open files.
func ownersOf(want map[uint64]bool) map[uint64]int {
	owner := map[uint64]int{}
	procs, err := os.ReadDir("/proc")
	if err != nil {
		return owner
	}
	for _, p := range procs {
		pid, err := strconv.Atoi(p.Name())
		if err != nil {
			continue
		}
		fds, err := os.ReadDir(filepath.Join("/proc", p.Name(), "fd"))
		if err != nil {
			continue // another user's, or gone
		}
		for _, fd := range fds {
			link, err := os.Readlink(filepath.Join("/proc", p.Name(), "fd", fd.Name()))
			if err != nil || !strings.HasPrefix(link, "socket:[") {
				continue
			}
			inode, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimPrefix(link, "socket:["), "]"), 10, 64)
			if err == nil && want[inode] {
				if _, taken := owner[inode]; !taken {
					owner[inode] = pid
				}
			}
		}
	}
	return owner
}
