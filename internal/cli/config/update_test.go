package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestUpdateWritesTheChangeToTheStateAsItIsNow(t *testing.T) {
	home := t.TempDir()
	t.Setenv("QALUM_CONFIG_HOME", home)
	// Another writer saved a server after this process would have read.
	s := DefaultState()
	_ = s.AddServer(ServerEntry{Name: "work", Host: "work.example.com"})
	if err := Save(s); err != nil {
		t.Fatal(err)
	}
	if err := Update(func(s *State) error {
		return s.AddConnection(ConnectionEntry{Name: "web", ServicePort: 3000})
	}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got.Servers["work"]; !ok {
		t.Fatal("Update wrote back a state that lost the server saved before it")
	}
	if _, ok := got.Connections["web"]; !ok {
		t.Fatal("Update did not write its change")
	}
}

func TestARefusedUpdateWritesNothing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("QALUM_CONFIG_HOME", home)
	if err := Save(DefaultState()); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(home, FileName))
	refused := errors.New("refused")
	err := Update(func(s *State) error {
		_ = s.AddServer(ServerEntry{Name: "work", Host: "work.example.com"})
		return refused
	})
	if !errors.Is(err, refused) {
		t.Fatalf("Update = %v, want the change's own error", err)
	}
	var se *StoreError
	if errors.As(err, &se) {
		t.Fatal("a refused change was reported as a store failure")
	}
	after, _ := os.ReadFile(filepath.Join(home, FileName))
	if string(before) != string(after) {
		t.Fatal("a refused change was written")
	}
}

func TestUpdateReportsAnUnreadableConfigAsAStoreError(t *testing.T) {
	home := t.TempDir()
	t.Setenv("QALUM_CONFIG_HOME", home)
	if err := os.WriteFile(filepath.Join(home, FileName), []byte("{{{"), 0o600); err != nil {
		t.Fatal(err)
	}
	called := false
	err := Update(func(*State) error { called = true; return nil })
	var se *StoreError
	if !errors.As(err, &se) || se.Op != "load" || called {
		t.Fatalf("Update = %v (called %v), want a load StoreError before any change", err, called)
	}
}

// Every one of many concurrent read-change-writes survives: the lock makes
// them take turns, so none writes back a state that misses another's change.
func TestConcurrentUpdatesLoseNoChange(t *testing.T) {
	home := t.TempDir()
	t.Setenv("QALUM_CONFIG_HOME", home)
	const n = 24
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs <- Update(func(s *State) error {
				return s.AddConnection(ConnectionEntry{Name: fmt.Sprintf("c%02d", i), ServicePort: 3000 + i})
			})
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("Update: %v", err)
		}
	}
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Connections) != n {
		t.Fatalf("%d of %d changes survived", len(got.Connections), n)
	}
}

func TestSaveLeavesNoTemporaryFileBehind(t *testing.T) {
	home := t.TempDir()
	t.Setenv("QALUM_CONFIG_HOME", home)
	for i := 0; i < 3; i++ {
		if err := Save(DefaultState()); err != nil {
			t.Fatal(err)
		}
	}
	entries, _ := os.ReadDir(home)
	for _, e := range entries {
		if e.Name() != FileName && e.Name() != LockFileName {
			t.Fatalf("left behind %s", e.Name())
		}
		if strings.HasPrefix(e.Name(), ".") {
			t.Fatalf("temporary file %s left behind", e.Name())
		}
	}
}

func TestLoadOnAMissingHomeCreatesNothing(t *testing.T) {
	home := filepath.Join(t.TempDir(), "absent")
	t.Setenv("QALUM_CONFIG_HOME", home)
	if _, err := Load(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(home); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("reading created the config home: %v", err)
	}
}
