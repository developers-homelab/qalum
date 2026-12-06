package setting

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/developers-homelab/qalum/internal/config"
)

// settings_test.go pins the setting system to ABP's behaviour: a value comes
// from the most specific provider the definition allows, the default and the
// configuration cannot be written, a value equal to its fallback is cleared,
// and a list item the configuration sets is the configuration's alone.

type memStore struct {
	mu   sync.Mutex
	rows map[[3]string]string // name, provider, key
}

func newMemStore() *memStore { return &memStore{rows: map[[3]string]string{}} }

func (m *memStore) Values(_ context.Context, provider, key string) (map[string]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]string{}
	for k, v := range m.rows {
		if k[1] == provider && k[2] == key {
			out[k[0]] = v
		}
	}
	return out, nil
}

func (m *memStore) ValuesOf(_ context.Context, name, provider string) (map[string]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]string{}
	for k, v := range m.rows {
		if k[0] == name && k[1] == provider {
			out[k[2]] = v
		}
	}
	return out, nil
}

func (m *memStore) Apply(_ context.Context, provider, key string, set map[string]string, clear []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, n := range clear {
		delete(m.rows, [3]string{n, provider, key})
	}
	for n, v := range set {
		m.rows[[3]string{n, provider, key}] = v
	}
	return nil
}

func resolvedFrom(t *testing.T, yaml string, env ...string) *config.Resolved {
	t.Helper()
	path := ""
	if yaml != "" {
		path = filepath.Join(t.TempDir(), "qalum.yaml")
		if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r, err := config.LoadMerged(path, env, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func newSettings(t *testing.T, yaml string, env ...string) (*Settings, *memStore) {
	t.Helper()
	store := newMemStore()
	s, err := New(context.Background(), store, resolvedFrom(t, yaml, env...), make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	return s, store
}

func str(v string) *string { return &v }

func TestAValueComesFromTheMostSpecificProviderThatHasOne(t *testing.T) {
	s, _ := newSettings(t, "console:\n  pollInterval: 10s\n")
	ctx := context.Background()

	v, _ := s.Get("console.pollInterval")
	if v.Value != "10s" || v.Provider != ProviderConfig || v.Chain[1].Source != string(config.SourceFile) {
		t.Fatalf("pollInterval = %q from %s (%v), want 10s from the file", v.Value, v.Provider, v.Chain)
	}
	if v, _ := s.Get("console.sessionTTL"); v.Value != "720h" || v.Provider != ProviderDefault {
		t.Errorf("sessionTTL = %q from %s, want the built-in 720h", v.Value, v.Provider)
	}
	if _, err := s.Set(ctx, ProviderGlobal, "", []Change{{"console.pollInterval", str("30s")}}); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.Get("console.pollInterval"); v.Value != "30s" || v.Provider != ProviderGlobal {
		t.Errorf("after a global value pollInterval = %q from %s, want 30s from global", v.Value, v.Provider)
	}
	if got := s.Duration("console.pollInterval").String(); got != "30s" {
		t.Errorf("Duration = %s", got)
	}
}

func TestTheDefaultAndTheConfigurationCannotBeWritten(t *testing.T) {
	s, _ := newSettings(t, "")
	ctx := context.Background()
	for _, p := range []string{ProviderDefault, ProviderConfig} {
		if _, err := s.Set(ctx, p, "", []Change{{"console.pollInterval", str("30s")}}); !errors.Is(err, ErrReadOnlyProvider) {
			t.Errorf("writing %s: err = %v, want ErrReadOnlyProvider", p, err)
		}
	}
	// A deployment-only key takes no stored value.
	if _, err := s.Set(ctx, ProviderGlobal, "", []Change{{"server.listen", str(":9999")}}); !errors.Is(err, ErrProviderNotAllow) {
		t.Errorf("server.listen under global: err = %v, want ErrProviderNotAllow", err)
	}
	// Nor can an account hold a value of a global-only setting.
	if _, err := s.Set(ctx, ProviderUser, "p1", []Change{{"console.pollInterval", str("30s")}}); !errors.Is(err, ErrProviderNotAllow) {
		t.Errorf("pollInterval under user: err = %v, want ErrProviderNotAllow", err)
	}
	if _, err := s.Set(ctx, ProviderGlobal, "", []Change{{"no.such.key", str("x")}}); !errors.Is(err, ErrUnknownSetting) {
		t.Errorf("an unknown key: err = %v, want ErrUnknownSetting", err)
	}
}

func TestAValueEqualToItsFallbackIsClearedAndNilClears(t *testing.T) {
	s, store := newSettings(t, "")
	ctx := context.Background()
	// 5s is the built-in default: storing it stores nothing (ABP).
	applied, err := s.Set(ctx, ProviderGlobal, "", []Change{{"console.pollInterval", str("5s")}})
	if err != nil || applied != nil || len(store.rows) != 0 {
		t.Fatalf("storing the default: applied %v, err %v, rows %v; want nothing stored", applied, err, store.rows)
	}
	s.Set(ctx, ProviderGlobal, "", []Change{{"console.pollInterval", str("9s")}})
	applied, err = s.Set(ctx, ProviderGlobal, "", []Change{{"console.pollInterval", nil}})
	if err != nil || len(applied) != 1 || applied[0].HasTo || applied[0].From != "9s" {
		t.Fatalf("clearing: applied %v, err %v", applied, err)
	}
	if v, _ := s.Get("console.pollInterval"); v.Provider != ProviderDefault {
		t.Errorf("after clearing, pollInterval comes from %s, want the default", v.Provider)
	}
}

func TestAnInvalidValueIsRefusedAndNothingInTheBatchIsWritten(t *testing.T) {
	s, store := newSettings(t, "")
	ctx := context.Background()
	_, err := s.Set(ctx, ProviderGlobal, "", []Change{
		{"console.sessionTTL", str("48h")},
		{"console.pollInterval", str("100ms")},
	})
	var invalid *InvalidError
	if !errors.As(err, &invalid) || invalid.Name != "console.pollInterval" {
		t.Fatalf("err = %v, want the poll interval refused", err)
	}
	if len(store.rows) != 0 {
		t.Errorf("rows = %v after a refused batch, want none", store.rows)
	}
	if _, err := s.Set(ctx, ProviderGlobal, "", []Change{{"identity.registration", str("sometimes")}}); !errors.As(err, &invalid) {
		t.Errorf("an enum outside its values: err = %v", err)
	}
	if _, err := s.Set(ctx, ProviderGlobal, "", []Change{{"limits.maxRequestBody", str("1 MiB")}}); err != nil {
		t.Errorf("a size in the value grammar: err = %v", err)
	}
	if v, _ := s.Get("limits.maxRequestBody"); v.Value != "1MiB" {
		t.Errorf("maxRequestBody stored as %q, want the canonical 1MiB", v.Value)
	}
}

func TestAnAccountsOwnValueComesFirstForThatAccountOnly(t *testing.T) {
	s, _ := newSettings(t, "")
	ctx := context.Background()
	s.Set(ctx, ProviderGlobal, "", []Change{{RemoteAccess, str("allow")}})
	s.Set(ctx, ProviderUser, "p1", []Change{{RemoteAccess, str("deny")}})

	if v, _ := s.ForUser(ctx, RemoteAccess, "p1"); v.Value != "deny" || v.Provider != ProviderUser {
		t.Errorf("p1 = %q from %s, want its own deny", v.Value, v.Provider)
	}
	if v, _ := s.ForUser(ctx, RemoteAccess, "p2"); v.Value != "allow" || v.Provider != ProviderGlobal {
		t.Errorf("p2 = %q from %s, want the global allow", v.Value, v.Provider)
	}
	// RemoteAccess is never in the configuration file.
	if v, _ := s.Get(RemoteAccess); len(v.Chain) != 3 || v.Chain[0].Has {
		t.Errorf("RemoteAccess chain = %v, want user (empty without an account), global and default", v.Chain)
	}
}

func TestAListItemTheConfigurationSetsIsLockedAndStoredItemsAreAdded(t *testing.T) {
	s, _ := newSettings(t, "control:\n  host: control.example.com\ndomains:\n  - id: main\n    host: tunnel.example.com\n    default: true\n")
	ctx := context.Background()

	if _, err := s.Set(ctx, ProviderGlobal, "", []Change{{"domains.0.host", str("other.example.com")}}); !errors.Is(err, ErrLocked) {
		t.Fatalf("overwriting the configured domain: err = %v, want ErrLocked", err)
	}
	if _, err := s.Set(ctx, ProviderGlobal, "", []Change{{"domains.0.host", nil}}); !errors.Is(err, ErrLocked) {
		t.Fatalf("removing the configured domain: err = %v, want ErrLocked", err)
	}
	next := s.NextIndex(ListDomains)
	if next != 1 {
		t.Fatalf("NextIndex = %d, want 1", next)
	}
	if _, err := s.Set(ctx, ProviderGlobal, "", []Change{
		{ItemName(ListDomains, next, "id"), str("extra")},
		{ItemName(ListDomains, next, "host"), str("extra.example.com")},
	}); err != nil {
		t.Fatal(err)
	}
	items := s.Items(ListDomains)
	if len(items) != 2 || items[0].Provider != ProviderConfig || items[1].Provider != ProviderGlobal ||
		items[1].Fields["host"] != "extra.example.com" || items[1].Fields["default"] != "false" {
		t.Errorf("items = %+v", items)
	}
	if v, _ := s.Get("domains.0.host"); !v.Locked || v.Provider != ProviderConfig {
		t.Errorf("domains.0.host = %+v, want locked to the configuration", v)
	}
}

func TestAStoredItemTheConfigurationLaterSetsIsShadowed(t *testing.T) {
	store := newMemStore()
	store.rows[[3]string{"domains.0.host", ProviderGlobal, ""}] = "stored.example.com"
	store.rows[[3]string{"domains.0.id", ProviderGlobal, ""}] = "stored"
	s, err := New(context.Background(), store,
		resolvedFrom(t, "domains:\n  - id: main\n    host: tunnel.example.com\n"), make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	items := s.Items(ListDomains)
	if len(items) != 1 || items[0].Fields["host"] != "tunnel.example.com" {
		t.Errorf("items = %+v, want the configuration's item at index 0", items)
	}
}

func TestListValidatorsAndRemovalChecksSeeTheListAfterTheChange(t *testing.T) {
	s, _ := newSettings(t, "")
	ctx := context.Background()
	s.Validators = map[string]ListValidator{ListDomains: func(items []Item) error {
		for _, it := range items {
			if strings.HasSuffix(it.Fields["host"], ".invalid") {
				return &InvalidError{Name: "domains", Reason: "bad host"}
			}
		}
		return nil
	}}
	refuse := errors.New("tunnels are open")
	s.CanRemove = func(context.Context, string, Item) error { return refuse }

	if _, err := s.Set(ctx, ProviderGlobal, "", []Change{{"domains.0.host", str("x.invalid")}}); err == nil {
		t.Fatal("the validator did not see the new item")
	}
	if _, err := s.Set(ctx, ProviderGlobal, "", []Change{{"domains.0.host", str("ok.example.com")}, {"domains.0.id", str("ok")}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Set(ctx, ProviderGlobal, "", []Change{{"domains.0.host", nil}, {"domains.0.id", nil}}); !errors.Is(err, refuse) {
		t.Errorf("removing an item: err = %v, want the removal check's", err)
	}
}

func TestAnEncryptedValueIsSealedAtRestAndBoundToItsName(t *testing.T) {
	s, store := newSettings(t, "")
	ctx := context.Background()
	name := ItemName(ListProviders, 0, "clientSecret")
	if _, err := s.Set(ctx, ProviderGlobal, "", []Change{{name, str("hunter2")}, {ItemName(ListProviders, 0, "id"), str("corp")}}); err != nil {
		t.Fatal(err)
	}
	raw := store.rows[[3]string{name, ProviderGlobal, ""}]
	if raw == "" || strings.Contains(raw, "hunter2") {
		t.Fatalf("stored %q, want it sealed", raw)
	}
	if v, _ := s.Get(name); v.Value != "hunter2" || !v.Definition.Secret {
		t.Errorf("read back %q (secret %v)", v.Value, v.Definition.Secret)
	}
	// Moved to another name it does not open.
	store.rows[[3]string{ItemName(ListProviders, 1, "clientSecret"), ProviderGlobal, ""}] = raw
	if err := s.Refresh(ctx); err == nil {
		t.Error("a sealed value opened under another name")
	}
}

func TestEveryConfigurationKeyIsDefinedWithTheConfigurationsDefault(t *testing.T) {
	r := NewRegistry()
	defaults := config.DefaultFlat()
	for _, key := range config.Keys() {
		d, _, ok := r.Lookup(strings.ReplaceAll(key, "<n>", "0"))
		if !ok {
			t.Errorf("%s has no definition", key)
			continue
		}
		if !d.Allows(ProviderConfig) || !d.Allows(ProviderDefault) {
			t.Errorf("%s does not allow the configuration and the default: %v", key, d.Providers)
		}
		// An empty registration means the built-in mode (ID-045), which the
		// definition states outright.
		if v, ok := defaults[key]; ok && d.Default != v && key != "identity.registration" {
			t.Errorf("%s defaults to %q, the configuration to %q", key, d.Default, v)
		}
	}
	for _, name := range []string{"server.listen", "database.url", "seed.password", "identity.localAccounts", "console.enabled", "limits.maxHeaderBytes"} {
		d, _, _ := r.Lookup(name)
		if d.Writable() {
			t.Errorf("%s can be stored at run time; it is the deployment's", name)
		}
	}
	for _, name := range []string{"database.url", "cache.url", "seed.password", "identity.providers.0.clientSecret"} {
		if d, _, _ := r.Lookup(name); !d.Secret {
			t.Errorf("%s is not secret", name)
		}
	}
}
