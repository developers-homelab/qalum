package config

import (
	"errors"
	"testing"
)

func TestRenameConnectionKeepsEverySettingUnderTheNewName(t *testing.T) {
	s := DefaultState()
	_ = s.AddConnection(ConnectionEntry{Name: "web", App: "shop", ServicePort: 3000, Restart: RestartAlways, Inspect: true})
	_ = s.AddConnection(ConnectionEntry{Name: "api", ServicePort: 4000})
	if err := s.RenameConnection("web", "store"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Connections["web"]; ok {
		t.Fatal("the old name is still there")
	}
	want := ConnectionEntry{Name: "store", App: "shop", ServicePort: 3000, Restart: RestartAlways, Inspect: true}
	if got := s.Connections["store"]; got != want {
		t.Fatalf("renamed = %+v, want %+v", got, want)
	}
	for _, c := range []struct {
		old, new string
		want     error
	}{
		{"nope", "x", ErrNotFound},
		{"store", "api", ErrAlreadyExists},
		{"store", "store", ErrAlreadyExists},
		{"store", "", ErrInvalidConnectionName},
		{"store", " \t", ErrInvalidConnectionName},
	} {
		if err := s.RenameConnection(c.old, c.new); !errors.Is(err, c.want) {
			t.Errorf("rename %q to %q = %v, want %v", c.old, c.new, err, c.want)
		}
	}
	if len(s.Connections) != 2 {
		t.Fatalf("a refused rename changed the state: %+v", s.Connections)
	}
}
