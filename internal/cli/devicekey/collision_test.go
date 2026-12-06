package devicekey

import (
	"os"
	"path/filepath"
	"testing"
)

// Names the sanitising changes used to share a file, and so a credential:
// logging out of one revoked the key of the other.
func TestDifferentServerNamesNeverShareAKeyFile(t *testing.T) {
	s := NewStore(t.TempDir())
	names := []string{
		"https://a.example.com", "https://a.example.com/", "HTTPS://A.example.com",
		"a/b", "a_b", "a.example.com", "qa",
	}
	seen := map[string]string{}
	for _, n := range names {
		p, err := s.path(n)
		if err != nil {
			t.Fatalf("path(%q): %v", n, err)
		}
		if other, dup := seen[p]; dup {
			t.Errorf("%q and %q share %s", n, other, p)
		}
		seen[p] = n
	}
}

// A name the sanitising leaves alone keeps the file it always had.
func TestAPlainServerNameKeepsItsFileName(t *testing.T) {
	s := NewStore(t.TempDir())
	for _, n := range []string{"qa", "work.example.com", "staging-1"} {
		p, _ := s.path(n)
		if want := n + ".json"; filepath.Base(p) != want {
			t.Errorf("path(%q) = %s, want %s", n, filepath.Base(p), want)
		}
	}
}

func TestKeysForTwoNamesOfOneShapeStayApart(t *testing.T) {
	s := NewStore(t.TempDir())
	a, b := "https://a.example.com", "https://a.example.com/"
	ka, err := s.Generate(a)
	if err != nil {
		t.Fatal(err)
	}
	kb, err := s.Generate(b)
	if err != nil {
		t.Fatal(err)
	}
	ka.KeyID, kb.KeyID = "key-a", "key-b"
	if err := s.Save(ka); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(kb); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Load(a); got == nil || got.KeyID != "key-a" {
		t.Fatalf("Load(a) = %+v, want key-a", got)
	}
	if gone, err := s.Delete(b); err != nil || !gone {
		t.Fatalf("Delete(b) = %v, %v", gone, err)
	}
	if got, err := s.Load(a); err != nil || got.KeyID != "key-a" {
		t.Errorf("deleting b's key took a's with it: %+v, %v", got, err)
	}
}

// A key filed under the bare sanitised name (before the hash existed) is still
// found for the server it records, is moved on the next save, and is never
// handed to another server that sanitises to the same name.
func TestAKeyFiledUnderTheOldNameIsStillFound(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	name := "https://a.example.com/"
	legacy := filepath.Join(dir, "https___a.example.com.json")
	if err := os.WriteFile(legacy, []byte(`{"key_id":"old","server":"https://a.example.com/","public_key":"x","private_key":"y"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if got, err := s.Load(name); err != nil || got.KeyID != "old" {
		t.Fatalf("Load = %+v, %v; want the old key", got, err)
	}
	if _, err := s.Load("HTTPS://A.example.com"); err != ErrNoKey {
		t.Errorf("another server was handed the old file: err = %v", err)
	}

	k, _ := s.Load(name)
	k.KeyID = "new"
	if err := s.Save(k); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Error("the old file was left behind as a second copy of the key")
	}
	if got, err := s.Load(name); err != nil || got.KeyID != "new" {
		t.Errorf("after the move: %+v, %v", got, err)
	}
}
