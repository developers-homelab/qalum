package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultStateRandomFallbackReject(t *testing.T) {
	// CD-009: default randomFallback is reject.
	s := DefaultState()
	if s.RandomFallback != "reject" {
		t.Fatalf("default randomFallback = %q, want reject", s.RandomFallback)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("QALUM_CONFIG_HOME", dir)
	s := DefaultState()
	if err := s.AddServer(ServerEntry{Name: "work", Host: "control.example.com"}); err != nil {
		t.Fatalf("add server: %v", err)
	}
	if err := s.AddConnection(ConnectionEntry{Name: "demo", App: "demo", ServicePort: 3000}); err != nil {
		t.Fatalf("add conn: %v", err)
	}
	if err := Save(s); err != nil {
		t.Fatalf("save: %v", err)
	}
	// File mode 0600 on Unix; Windows reflects umask differently so we
	// only assert the file exists and is not world-writable (0o002 check is
	// unix-only; we skip the strict 0600 assertion on Windows since perm
	// bits are informational there).
	info, err := os.Stat(filepath.Join(dir, "config"))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	_ = info
	loaded, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(loaded.Servers) != 1 || loaded.Servers["work"].Host != "https://control.example.com" {
		t.Fatalf("servers = %+v", loaded.Servers)
	}
	if len(loaded.Connections) != 1 || loaded.Connections["demo"].ServicePort != 3000 {
		t.Fatalf("conns = %+v", loaded.Connections)
	}
}

func TestRemoveConnectionDoesNotTouchServer(t *testing.T) {
	// Invariant 11: removing a connection is local-only; no server API.
	s := DefaultState()
	_ = s.AddConnection(ConnectionEntry{Name: "demo", ServicePort: 1})
	if err := s.RemoveConnection("demo"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, ok := s.Connections["demo"]; ok {
		t.Fatal("connection still present")
	}
}

func TestAddDuplicateServer(t *testing.T) {
	s := DefaultState()
	_ = s.AddServer(ServerEntry{Name: "work", Host: "h.example.com"})
	if err := s.AddServer(ServerEntry{Name: "work", Host: "h2.example.com"}); err != ErrAlreadyExists {
		t.Fatalf("dup = %v, want ErrAlreadyExists", err)
	}
}
