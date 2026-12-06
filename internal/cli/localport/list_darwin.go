//go:build darwin

package localport

import (
	"errors"
	"os/exec"
	"strconv"
	"strings"
)

// lsofPath is the lsof macOS ships. The release builds have no cgo
// (ci/build-binaries.sh), so libproc is out of reach and lsof is the way in.
const lsofPath = "/usr/sbin/lsof"

// List asks lsof for the listening TCP sockets, then for their owners'
// working directories.
func List() ([]Listener, error) {
	out, err := runLsof("-nP", "-iTCP", "-sTCP:LISTEN", "-Fpctn")
	if err != nil {
		return nil, err
	}
	var ls []Listener
	pids := map[int]bool{}
	for _, p := range parseLsof(out) {
		for _, f := range p.Files {
			addr, port, ok := lsofListenAddr(f.Name, f.Type)
			if !ok {
				continue
			}
			ls = append(ls, Listener{Port: port, Addr: addr, PID: p.PID, Name: p.Name})
			pids[p.PID] = true
		}
	}
	if len(ls) == 0 {
		return nil, nil
	}
	list := make([]string, 0, len(pids))
	for pid := range pids {
		list = append(list, strconv.Itoa(pid))
	}
	cwds := map[int]string{}
	if out, err := runLsof("-a", "-d", "cwd", "-p", strings.Join(list, ","), "-Fpn"); err == nil {
		for _, p := range parseLsof(out) {
			for _, f := range p.Files {
				if f.FD == "cwd" && f.Name != "" {
					cwds[p.PID] = f.Name
				}
			}
		}
	}
	for i := range ls {
		if cwd, ok := cwds[ls[i].PID]; ok {
			ls[i].Cwd = cwd
		} else {
			ls[i].CwdErr = errors.New("working directory not visible")
		}
	}
	return ls, nil
}

// runLsof runs lsof. It exits 1 when it finds nothing, which is an answer,
// not a failure.
func runLsof(args ...string) ([]byte, error) {
	out, err := exec.Command(lsofPath, args...).Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 && len(out) == 0 {
		return nil, nil
	}
	return out, err
}
