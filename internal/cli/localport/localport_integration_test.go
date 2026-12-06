//go:build integration

package localport

import (
	"errors"
	"net"
	"os"
	"testing"
)

func TestListFindsThisProcessListeningHere(t *testing.T) {
	// The real listing, on this machine: a socket this test opens is found,
	// owned by this process, started in this directory.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	ls, err := List()
	if errors.Is(err, ErrUnsupported) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if !Owned(ls, port, os.Getpid()) {
		t.Fatalf("port %d owned by pid %d not in the listing", port, os.Getpid())
	}
	wd, _ := os.Getwd()
	r := Select(ls, wd, port, port)
	if len(r.Candidates) != 1 || r.Candidates[0].PID != os.Getpid() || r.Candidates[0].Host != "127.0.0.1" {
		t.Fatalf("Select = %+v, want this process at 127.0.0.1", r)
	}
	if r := Select(ls, t.TempDir(), port, port); len(r.Candidates) != 0 {
		t.Errorf("Select in another directory = %+v, want none", r)
	}
}
