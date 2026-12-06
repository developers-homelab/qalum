package localport

import (
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func mustDir(t *testing.T, parts ...string) string {
	t.Helper()
	p := filepath.Join(parts...)
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

var (
	v4lo  = netip.MustParseAddr("127.0.0.1")
	v4any = netip.IPv4Unspecified()
	v6lo  = netip.MustParseAddr("::1")
	v6any = netip.IPv6Unspecified()
	lan   = netip.MustParseAddr("192.168.1.20")
)

func ports(r Result) []int {
	var out []int
	for _, c := range r.Candidates {
		out = append(out, c.Port)
	}
	return out
}

func TestSelectTakesOnlyServersStartedInTheLocalConfigDir(t *testing.T) {
	// CD-095: the port the other service holds is exactly the one the dev
	// server moved away from, so it must never be picked.
	base := t.TempDir()
	local := mustDir(t, base, "local")
	sub := mustDir(t, local, "apps", "web")
	other := mustDir(t, base, "other")
	sibling := mustDir(t, base, "local config-two") // shares a prefix, is not inside

	ls := []Listener{
		{Port: 5173, Addr: v4lo, PID: 10, Name: "node", Cwd: other},
		{Port: 5174, Addr: v4lo, PID: 11, Name: "node", Cwd: local},
		{Port: 5175, Addr: v4lo, PID: 12, Name: "node", Cwd: sub},
		{Port: 5176, Addr: v4lo, PID: 13, Name: "node", Cwd: sibling},
	}
	if got := ports(Select(ls, local, 0, 0)); len(got) != 2 || got[0] != 5174 || got[1] != 5175 {
		t.Errorf("local config = %v, want [5174 5175] (its own and its subdirectory's)", got)
	}
	if got := ports(Select(ls, sub, 0, 0)); len(got) != 1 || got[0] != 5175 {
		t.Errorf("serviceDir = %v, want [5175]", got)
	}
	if got := ports(Select(ls, local, 5175, 5199)); len(got) != 1 || got[0] != 5175 {
		t.Errorf("range = %v, want [5175]", got)
	}
}

func TestSelectOnlyCountsWhatLoopbackReaches(t *testing.T) {
	dir := t.TempDir()
	ls := []Listener{
		{Port: 3000, Addr: lan, PID: 1, Cwd: dir},
		{Port: 3001, Addr: v4any, PID: 2, Cwd: dir},
		{Port: 3002, Addr: v6lo, PID: 3, Cwd: dir},
	}
	r := Select(ls, dir, 0, 0)
	if got := ports(r); len(got) != 2 || got[0] != 3001 || got[1] != 3002 {
		t.Fatalf("ports = %v, want [3001 3002]", got)
	}
	// CD-097: IPv4 is reached at 127.0.0.1; an IPv6-only server at ::1.
	if r.Candidates[0].Host != "127.0.0.1" || r.Candidates[1].Host != "::1" {
		t.Errorf("hosts = %q, %q", r.Candidates[0].Host, r.Candidates[1].Host)
	}
}

func TestSelectCountsOneServerOnBothFamiliesOnce(t *testing.T) {
	dir := t.TempDir()
	ls := []Listener{
		{Port: 5173, Addr: v6any, PID: 7, Cwd: dir},
		{Port: 5173, Addr: v4any, PID: 7, Cwd: dir},
	}
	r := Select(ls, dir, 0, 0)
	if len(r.Candidates) != 1 || r.Candidates[0].Host != "127.0.0.1" {
		t.Errorf("candidates = %+v, want one, at 127.0.0.1", r.Candidates)
	}
}

func TestSelectSaysHowManyItCouldNotInspect(t *testing.T) {
	dir := t.TempDir()
	ls := []Listener{
		{Port: 1, Addr: v4lo, PID: 40, CwdErr: errors.New("access denied")},
		{Port: 2, Addr: v6lo, PID: 40, CwdErr: errors.New("access denied")},
		{Port: 3, Addr: v4lo, PID: 41, CwdErr: errors.New("access denied")},
		{Port: 4, Addr: lan, PID: 42, CwdErr: errors.New("access denied")}, // not reachable anyway
		{Port: 5, Addr: v4lo, PID: 43, System: true, CwdErr: errors.New("system process")},
	}
	if r := Select(ls, dir, 0, 0); len(r.Candidates) != 0 || r.Uninspected != 2 {
		t.Errorf("result = %+v, want none and 2 processes uninspected", r)
	}
}

func TestSelectMatchesTheDirectoryNotItsSpelling(t *testing.T) {
	// A junction or symlink names the local config twice; so does letter case on
	// Windows and macOS.
	base := t.TempDir()
	local := mustDir(t, base, "Local config")
	link := filepath.Join(base, "link")
	if err := os.Symlink(local, link); err != nil {
		t.Logf("no symlink here (%v); checking letter case only", err)
	} else {
		ls := []Listener{{Port: 9000, Addr: v4lo, PID: 1, Cwd: filepath.Join(link)}}
		if got := ports(Select(ls, local, 0, 0)); len(got) != 1 {
			t.Errorf("cwd through a link = %v, want the service", got)
		}
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		ls := []Listener{{Port: 9001, Addr: v4lo, PID: 1, Cwd: strings.ToLower(local)}}
		if got := ports(Select(ls, local, 0, 0)); len(got) != 1 {
			t.Errorf("cwd in another case = %v, want the service", got)
		}
	}
}

func TestOwned(t *testing.T) {
	ls := []Listener{{Port: 5173, Addr: v4lo, PID: 9}, {Port: 5174, Addr: lan, PID: 9}}
	if !Owned(ls, 5173, 9) || Owned(ls, 5173, 10) || Owned(ls, 5174, 9) || Owned(ls, 5175, 9) {
		t.Error("Owned answered wrongly")
	}
}

func TestParseProcNetTCP(t *testing.T) {
	tcp := []byte(`  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:1435 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 31337 1 0000000000000000 100 0 0 10 0
   1: 00000000:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 31338 1 0000000000000000 100 0 0 10 0
   2: 0100007F:1435 0100007F:D2A0 01 00000000:00000000 00:00000000 00000000  1000        0 31339 1 0000000000000000 20 4 30 10 -1
`)
	got := parseProcNetTCP(tcp, true)
	if len(got) != 2 || got[0].Addr != v4lo || got[0].Port != 5173 || got[0].Inode != 31337 ||
		got[1].Addr != v4any || got[1].Port != 8080 {
		t.Errorf("tcp = %+v", got)
	}
	tcp6 := []byte(`  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000000000000000000001000000:1435 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 41000 1 0000000000000000 100 0 0 10 0
   1: 00000000000000000000000000000000:1436 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 41001 1 0000000000000000 100 0 0 10 0
`)
	got = parseProcNetTCP(tcp6, true)
	if len(got) != 2 || got[0].Addr != v6lo || got[0].Port != 5173 || got[1].Addr != v6any || got[1].Port != 5174 {
		t.Errorf("tcp6 = %+v", got)
	}
}

func TestParseLsof(t *testing.T) {
	listen := []byte("p501\ncnode\nf23\ntIPv4\nn127.0.0.1:5173\nf24\ntIPv6\nn*:5174\np502\ncpython3.12\nf3\ntIPv6\nn[::1]:8000\n")
	procs := parseLsof(listen)
	if len(procs) != 2 || procs[0].PID != 501 || procs[0].Name != "node" || len(procs[0].Files) != 2 {
		t.Fatalf("procs = %+v", procs)
	}
	for _, tc := range []struct {
		f    lsofFile
		addr netip.Addr
		port int
	}{
		{procs[0].Files[0], v4lo, 5173},
		{procs[0].Files[1], v6any, 5174},
		{procs[1].Files[0], v6lo, 8000},
	} {
		addr, port, ok := lsofListenAddr(tc.f.Name, tc.f.Type)
		if !ok || addr != tc.addr || port != tc.port {
			t.Errorf("%+v = %v %d %v", tc.f, addr, port, ok)
		}
	}
	cwd := parseLsof([]byte("p501\nfcwd\nn/Users/me/local config\n"))
	if len(cwd) != 1 || cwd[0].Files[0].FD != "cwd" || cwd[0].Files[0].Name != "/Users/me/local config" {
		t.Errorf("cwd = %+v", cwd)
	}
}
