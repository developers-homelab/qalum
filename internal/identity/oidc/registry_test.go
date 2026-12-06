package oidc

import (
	"context"
	"errors"
	"testing"
)

type memStore struct{ rows map[string]Record }

func newMemStore() *memStore { return &memStore{rows: map[string]Record{}} }

func (m *memStore) List(context.Context) ([]Record, error) {
	var out []Record
	for _, r := range m.rows {
		out = append(out, r)
	}
	return out, nil
}
func (m *memStore) Get(_ context.Context, id string) (Record, error) {
	r, ok := m.rows[id]
	if !ok {
		return Record{}, ErrNotFound
	}
	return r, nil
}
func (m *memStore) Create(_ context.Context, r Record) error {
	if _, ok := m.rows[r.ID]; ok {
		return ErrConflict
	}
	m.rows[r.ID] = r
	return nil
}
func (m *memStore) Update(_ context.Context, r Record) error { m.rows[r.ID] = r; return nil }
func (m *memStore) Delete(_ context.Context, id string) error {
	delete(m.rows, id)
	return nil
}

func newRegistry(local bool, static ...ProviderConfig) (*Registry, *Manager) {
	m := NewManager(nil)
	r := NewRegistry(m, static, newMemStore(), local)
	_ = r.Reload(context.Background())
	return r, m
}

func input(id string) Input {
	return Input{ID: id, Issuer: "https://idp.example.com", ClientID: "c", ClientSecret: "s", Enabled: true}
}

var corp = ProviderConfig{ID: "corp", Issuer: "https://corp.example.com", ClientID: "c", ClientSecret: "x"}

func TestConfiguredProviderIsActiveAndReadOnly(t *testing.T) {
	r, m := newRegistry(true, corp)
	ctx := context.Background()

	if got := m.List(); len(got) != 1 || got[0] != "corp" {
		t.Fatalf("active = %v, want [corp]", got)
	}
	views, _ := r.List(ctx)
	if v := views[0]; v.Source != SourceConfig || !v.Active || !v.HasSecret {
		t.Fatalf("view = %+v", v)
	}
	if _, err := r.Update(ctx, Input{ID: "corp", ClientID: "other"}); !errors.Is(err, ErrReadOnly) {
		t.Errorf("update: err = %v, want ErrReadOnly", err)
	}
	if err := r.Delete(ctx, "corp"); !errors.Is(err, ErrReadOnly) {
		t.Errorf("delete: err = %v, want ErrReadOnly", err)
	}
	if _, err := r.Create(ctx, input("corp")); !errors.Is(err, ErrConflict) {
		t.Errorf("create with a configured id: err = %v, want ErrConflict", err)
	}
}

func TestCreatedProviderBecomesActiveWithoutRestart(t *testing.T) {
	r, m := newRegistry(true)
	v, err := r.Create(context.Background(), input("team"))
	if err != nil {
		t.Fatal(err)
	}
	if v.Source != SourceUI || !v.Active {
		t.Fatalf("view = %+v", v)
	}
	if got, ok := m.Get("team"); !ok || got.ClientSecret != "s" || got.Source != SourceUI {
		t.Fatalf("manager entry = %+v, %v", got, ok)
	}
}

func TestDisabledProviderIsNotOffered(t *testing.T) {
	r, m := newRegistry(true)
	ctx := context.Background()
	in := input("team")
	in.Enabled = false
	v, err := r.Create(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if v.Active || v.InactiveReason != InactiveDisabled {
		t.Fatalf("view = %+v", v)
	}
	if len(m.List()) != 0 {
		t.Fatalf("active = %v, want none", m.List())
	}
}

func TestConfigurationWinsOverAConsoleRowWithTheSameID(t *testing.T) {
	// A console provider created before the same id appeared in the
	// configuration must not take over the configured one.
	store := newMemStore()
	store.rows["corp"] = Record{ID: "corp", Issuer: "https://other.example.com", ClientID: "ui", Enabled: true}
	m := NewManager(nil)
	r := NewRegistry(m, []ProviderConfig{corp}, store, true)
	if err := r.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, _ := m.Get("corp")
	if got.Source != SourceConfig || got.Issuer != corp.Issuer {
		t.Fatalf("active corp = %+v, want the configured one", got)
	}
	views, _ := r.List(context.Background())
	if v := views[1]; v.Active || v.InactiveReason != InactiveShadowed {
		t.Fatalf("console row = %+v, want shadowed", v)
	}
}

func TestUpdateKeepsSecretWhenBlankAndRefusesIssuerChange(t *testing.T) {
	r, m := newRegistry(true)
	ctx := context.Background()
	if _, err := r.Create(ctx, input("team")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Update(ctx, Input{ID: "team", ClientID: "c2", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.Get("team"); got.ClientSecret != "s" || got.ClientID != "c2" {
		t.Fatalf("after blank-secret update: %+v", got)
	}
	if _, err := r.Update(ctx, Input{ID: "team", ClientID: "c2", ClientSecret: "new", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.Get("team"); got.ClientSecret != "new" {
		t.Fatalf("secret not replaced: %+v", got)
	}
	bad := input("team")
	bad.Issuer = "https://elsewhere.example.com"
	if _, err := r.Update(ctx, bad); !errors.Is(err, ErrInvalid) {
		t.Fatalf("issuer change: err = %v, want ErrInvalid", err)
	}
}

func TestRemovingTheLastWayInIsRefused(t *testing.T) {
	ctx := context.Background()

	r, _ := newRegistry(false)
	if _, err := r.Create(ctx, input("team")); err != nil {
		t.Fatal(err)
	}
	if err := r.Delete(ctx, "team"); !errors.Is(err, ErrLockout) {
		t.Errorf("delete last provider, no local accounts: err = %v, want ErrLockout", err)
	}
	off := input("team")
	off.Enabled = false
	if _, err := r.Update(ctx, off); !errors.Is(err, ErrLockout) {
		t.Errorf("disable last provider, no local accounts: err = %v, want ErrLockout", err)
	}

	// A configured provider is another way in, so the console one may go.
	r2, _ := newRegistry(false, corp)
	if _, err := r2.Create(ctx, input("team")); err != nil {
		t.Fatal(err)
	}
	if err := r2.Delete(ctx, "team"); err != nil {
		t.Errorf("delete with a configured provider remaining: %v", err)
	}

	// And with local accounts on there is always a password path.
	r3, _ := newRegistry(true)
	_, _ = r3.Create(ctx, input("team"))
	if err := r3.Delete(ctx, "team"); err != nil {
		t.Errorf("delete with local accounts on: %v", err)
	}
}

func TestValidation(t *testing.T) {
	r, _ := newRegistry(true)
	for name, mutate := range map[string]func(*Input){
		"uppercase id":   func(i *Input) { i.ID = "Team" },
		"empty id":       func(i *Input) { i.ID = "" },
		"id with slash":  func(i *Input) { i.ID = "a/b" },
		"empty clientID": func(i *Input) { i.ClientID = " " },
		"plain http":     func(i *Input) { i.Issuer = "http://idp.example.com" },
		"no scheme":      func(i *Input) { i.Issuer = "idp.example.com" },
		"query":          func(i *Input) { i.Issuer = "https://idp.example.com/?a=b" },
	} {
		in := input("team")
		mutate(&in)
		if _, err := r.Create(context.Background(), in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
	loop := input("local")
	loop.Issuer = "http://localhost:8081/realms/dev"
	if _, err := r.Create(context.Background(), loop); err != nil {
		t.Errorf("loopback http issuer refused: %v", err)
	}
}

func TestAProvidersRegistrationIsStoredNormalisedAndReachesTheManager(t *testing.T) {
	// AUTH-052: the setting a console-created provider is given is what the
	// user service reads back, on the same Reload that makes it active.
	r, m := newRegistry(true)
	ctx := context.Background()

	in := input("team")
	in.Registration = "  Auto "
	v, err := r.Create(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if v.Registration != "auto" {
		t.Fatalf("view registration = %q, want it stored as auto", v.Registration)
	}
	if got, ok := m.Registration("team"); !ok || got != "auto" {
		t.Fatalf("manager registration = (%q, %v), want auto", got, ok)
	}

	// An update with the field empty clears it back to "use the deployment's".
	in.Registration = ""
	if _, err := r.Update(ctx, in); err != nil {
		t.Fatal(err)
	}
	if got, ok := m.Registration("team"); !ok || got != "" {
		t.Fatalf("after clearing: (%q, %v), want empty", got, ok)
	}
	if _, ok := m.Registration("nobody"); ok {
		t.Error("an unknown provider reported a registration")
	}
}

func TestAConfiguredProvidersRegistrationIsShownAndActive(t *testing.T) {
	r, m := newRegistry(true, ProviderConfig{
		ID: "corp", Issuer: "https://corp.example.com", ClientID: "c", Registration: "auto",
	})
	if got, ok := m.Registration("corp"); !ok || got != "auto" {
		t.Fatalf("manager registration = (%q, %v), want auto", got, ok)
	}
	views, _ := r.List(context.Background())
	if views[0].Registration != "auto" {
		t.Fatalf("view registration = %q, want auto", views[0].Registration)
	}
}

func TestAnUnknownRegistrationIsRefused(t *testing.T) {
	// A typo must not silently fall back to the deployment's mode, which may be
	// more open than the administrator meant.
	r, _ := newRegistry(true)
	in := input("team")
	in.Registration = "yes"
	if _, err := r.Create(context.Background(), in); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid", err)
	}
}

func TestReplaceDropsDiscoveryOnlyWhenIssuerChanges(t *testing.T) {
	m := NewManager([]ProviderConfig{{ID: "a", Issuer: "https://a"}, {ID: "b", Issuer: "https://b"}})
	m.cache["a"], m.cache["b"] = nil, nil
	m.Replace([]ProviderConfig{{ID: "a", Issuer: "https://a"}, {ID: "b", Issuer: "https://b2"}})
	if _, ok := m.cache["a"]; !ok {
		t.Error("unchanged provider lost its cache")
	}
	if _, ok := m.cache["b"]; ok {
		t.Error("provider with a new issuer kept a stale discovery document")
	}
}
