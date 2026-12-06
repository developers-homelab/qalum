package setting

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/developers-homelab/qalum/internal/config"
)

// Store holds the values of the providers that can be written: global and
// user (ABP's ISettingManagementStore). Values arrive as stored, encrypted
// ones still sealed.
type Store interface {
	// Values reads every value under one provider key.
	Values(ctx context.Context, provider, key string) (map[string]string, error)
	// ValuesOf reads one setting's value under every key of a provider.
	ValuesOf(ctx context.Context, name, provider string) (map[string]string, error)
	// Apply sets and clears values under one provider key in one
	// transaction.
	Apply(ctx context.Context, provider, key string, set map[string]string, clear []string) error
}

// The errors the manager reports.
var (
	ErrUnknownSetting   = errors.New("setting: no such setting")
	ErrProviderNotAllow = errors.New("setting: the setting cannot be stored under this provider")
	ErrReadOnlyProvider = errors.New("setting: this provider cannot be written at run time")
	ErrLocked           = errors.New("setting: the deployment's configuration sets this list item")
)

// InvalidError is a value the definition, or its list, refuses.
type InvalidError struct {
	Name   string
	Reason string
}

func (e *InvalidError) Error() string { return e.Name + ": " + e.Reason }

// Layer is one provider's view of a setting.
type Layer struct {
	Provider string
	Key      string
	Value    string
	Has      bool
	// Source names where a configuration value came from: file,
	// environment or command line.
	Source string
}

// Value is a setting's effective value and where it came from.
type Value struct {
	Name       string
	Definition Definition
	Value      string
	Has        bool
	Provider   string
	// Chain lists every provider the definition allows, most specific
	// first, with what each holds.
	Chain []Layer
	// Locked is true for a list item field the deployment's configuration
	// sets: no stored value can replace it.
	Locked bool
}

// Item is one list item: its index, the provider its fields come from, and
// the fields.
type Item struct {
	Index    int
	Provider string
	Fields   map[string]string
}

// ListValidator checks a list as it would be after a change.
type ListValidator func(items []Item) error

// Settings is the setting system: ABP's setting provider for reading and its
// setting manager for writing.
type Settings struct {
	defs    *Registry
	store   Store
	crypt   *crypter
	config  map[string]string
	source  map[string]string
	Logger  *slog.Logger
	mu      sync.RWMutex
	global  map[string]string
	watches []func()

	// Validators check a list after a change, by list name.
	Validators map[string]ListValidator
	// CanRemove refuses removing a list item, for instance a tunnel domain
	// while tunnels are open.
	CanRemove func(ctx context.Context, list string, item Item) error
}

// New builds the setting system over a store and the merged configuration.
// key seals encrypted values. It reads the global values once.
func New(ctx context.Context, store Store, resolved *config.Resolved, key []byte) (*Settings, error) {
	s := &Settings{defs: NewRegistry(), store: store, config: map[string]string{}, source: map[string]string{}}
	if len(key) > 0 {
		c, err := newCrypter(key)
		if err != nil {
			return nil, err
		}
		s.crypt = c
	}
	if resolved != nil {
		flat := config.Flatten(resolved.Config)
		for _, k := range resolved.PresentKeys() {
			if v, ok := flat[k]; ok {
				s.config[k] = v
				src, _ := resolved.Present(k)
				s.source[k] = string(src)
			}
		}
		// The registration mode's predecessor (ID-045): autoProvision: true
		// with no registration still means auto.
		if _, ok := s.config["identity.registration"]; !ok && resolved.Config.Identity.AutoProvision {
			s.config["identity.registration"] = "auto"
			s.source["identity.registration"] = s.source["identity.autoProvision"]
		}
	}
	if err := s.Refresh(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

// Definitions is the registry.
func (s *Settings) Definitions() *Registry { return s.defs }

// Refresh rereads the global values, and tells every watcher when they
// changed. Another node's change reaches this one here.
func (s *Settings) Refresh(ctx context.Context) error {
	raw, err := s.store.Values(ctx, ProviderGlobal, "")
	if err != nil {
		return fmt.Errorf("setting: read global values: %w", err)
	}
	vals, err := s.open(ProviderGlobal, "", raw)
	if err != nil {
		return err
	}
	s.mu.Lock()
	changed := !sameValues(s.global, vals)
	s.global = vals
	watches := append([]func(){}, s.watches...)
	s.mu.Unlock()
	if changed {
		for _, w := range watches {
			w()
		}
	}
	return nil
}

// Run rereads the global values every interval until ctx ends, so that a
// change made on another node arrives within one interval.
func (s *Settings) Run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := s.Refresh(ctx); err != nil && s.Logger != nil {
				s.Logger.Warn("settings not refreshed", "error", err)
			}
		}
	}
}

// Watch calls f after every refresh that changed a global value.
func (s *Settings) Watch(f func()) {
	s.mu.Lock()
	s.watches = append(s.watches, f)
	s.mu.Unlock()
}

func sameValues(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

// open decrypts the values of encrypted definitions.
func (s *Settings) open(provider, key string, raw map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(raw))
	for name, v := range raw {
		def, _, ok := s.defs.Lookup(name)
		if ok && def.Encrypted && v != "" {
			if s.crypt == nil {
				return nil, fmt.Errorf("setting: %s is encrypted and no key is configured", name)
			}
			plain, err := s.crypt.open(name, provider, key, v)
			if err != nil {
				return nil, fmt.Errorf("setting: %s: %w", name, err)
			}
			v = plain
		}
		out[name] = v
	}
	return out, nil
}

func (s *Settings) globalValues() map[string]string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.global
}

// configHasItem reports whether the deployment's configuration sets any
// field of a list item: such an item is the deployment's, whole.
func (s *Settings) configHasItem(list string, index int) bool {
	prefix := list + "." + strconv.Itoa(index) + "."
	for k := range s.config {
		if strings.HasPrefix(k, prefix) {
			return true
		}
	}
	return false
}

// resolve looks a setting up provider by provider, most specific first.
// user holds the account's values when there is an account to ask about.
func (s *Settings) resolve(name string, def Definition, index int, user map[string]string, principalID string) Value {
	v := Value{Name: name, Definition: def}
	locked := def.List != "" && index >= 0 && s.configHasItem(def.List, index)
	v.Locked = locked
	global := s.globalValues()
	for _, p := range providerOrder {
		if !def.Allows(p) {
			continue
		}
		l := Layer{Provider: p}
		switch p {
		case ProviderUser:
			l.Key = principalID
			if principalID != "" && user != nil {
				l.Value, l.Has = user[name]
			}
		case ProviderGlobal:
			if !locked {
				l.Value, l.Has = global[name]
			}
		case ProviderConfig:
			l.Value, l.Has = s.config[name]
			l.Source = s.source[name]
		case ProviderDefault:
			l.Value, l.Has = def.Default, def.HasDefault
		}
		v.Chain = append(v.Chain, l)
		if l.Has && !v.Has {
			v.Value, v.Has, v.Provider = l.Value, true, p
		}
	}
	return v
}

// Get is a setting's effective value for the server as a whole: no account's
// own value counts.
func (s *Settings) Get(name string) (Value, error) {
	def, index, ok := s.defs.Lookup(name)
	if !ok {
		return Value{}, ErrUnknownSetting
	}
	return s.resolve(name, def, index, nil, ""), nil
}

// ForUser is a setting's effective value for one account, its own value
// first.
func (s *Settings) ForUser(ctx context.Context, name, principalID string) (Value, error) {
	def, index, ok := s.defs.Lookup(name)
	if !ok {
		return Value{}, ErrUnknownSetting
	}
	var user map[string]string
	if principalID != "" && def.Allows(ProviderUser) {
		raw, err := s.store.Values(ctx, ProviderUser, principalID)
		if err != nil {
			return Value{}, err
		}
		if user, err = s.open(ProviderUser, principalID, raw); err != nil {
			return Value{}, err
		}
	}
	return s.resolve(name, def, index, user, principalID), nil
}

// UserValues reads one setting's own value for every account that has one.
func (s *Settings) UserValues(ctx context.Context, name string) (map[string]string, error) {
	return s.store.ValuesOf(ctx, name, ProviderUser)
}

// String is a setting's effective value as text, "" when nothing holds one.
func (s *Settings) String(name string) string {
	v, err := s.Get(name)
	if err != nil {
		s.warn(name, err)
		return ""
	}
	return v.Value
}

// Bool is a boolean setting's effective value.
func (s *Settings) Bool(name string) bool { return s.String(name) == "true" }

// Int is a whole-number setting's effective value.
func (s *Settings) Int(name string) int {
	n, err := strconv.Atoi(s.String(name))
	if err != nil {
		s.warn(name, err)
	}
	return n
}

// Duration is a duration setting's effective value.
func (s *Settings) Duration(name string) time.Duration {
	d, err := time.ParseDuration(s.String(name))
	if err != nil {
		s.warn(name, err)
	}
	return d
}

// Size is a size setting's effective value in bytes.
func (s *Settings) Size(name string) int64 {
	b, err := config.ParseByteSize(s.String(name))
	if err != nil {
		s.warn(name, err)
	}
	return int64(b)
}

func (s *Settings) warn(name string, err error) {
	if s.Logger != nil {
		s.Logger.Warn("setting unreadable; using the zero value", "setting", name, "error", err)
	}
}

// Items lists a list's effective items in index order. An index the
// deployment's configuration sets is the deployment's item; any other index
// is a stored one.
func (s *Settings) Items(list string) []Item {
	return s.itemsWith(list, s.globalValues())
}

func (s *Settings) itemsWith(list string, global map[string]string) []Item {
	fields := s.defs.Fields(list)
	indices := map[int]bool{}
	collect := func(values map[string]string) {
		prefix := list + "."
		for k := range values {
			if !strings.HasPrefix(k, prefix) {
				continue
			}
			rest := strings.TrimPrefix(k, prefix)
			dot := strings.IndexByte(rest, '.')
			if dot < 0 {
				continue
			}
			if n, err := strconv.Atoi(rest[:dot]); err == nil && n >= 0 {
				indices[n] = true
			}
		}
	}
	collect(s.config)
	collect(global)
	var order []int
	for i := range indices {
		order = append(order, i)
	}
	sort.Ints(order)
	var out []Item
	for _, i := range order {
		item := Item{Index: i, Provider: ProviderGlobal, Fields: map[string]string{}}
		source := global
		if s.configHasItem(list, i) {
			item.Provider, source = ProviderConfig, s.config
		}
		for _, f := range fields {
			name := ItemName(list, i, f)
			if v, ok := source[name]; ok {
				item.Fields[f] = v
			} else if def, _, ok := s.defs.Lookup(name); ok && def.HasDefault {
				item.Fields[f] = def.Default
			}
		}
		out = append(out, item)
	}
	return out
}

// NextIndex is the index a new stored list item takes: past every index in
// use, so that it never lands on one the configuration sets.
func (s *Settings) NextIndex(list string) int {
	next := 0
	for _, it := range s.Items(list) {
		if it.Index >= next {
			next = it.Index + 1
		}
	}
	return next
}

// Change sets one value (Value non-nil) or clears it (nil), ABP's
// SetAsync(name, null) clearing a provider's value.
type Change struct {
	Name  string
	Value *string
}

// Applied is one change the manager made: the value before and after, "" and
// false where there was none.
type Applied struct {
	Name     string
	From, To string
	HadFrom  bool
	HasTo    bool
	Secret   bool
}

// Set changes values under one provider key, ABP's SettingManager.SetAsync
// for a batch: a provider the definition does not list is refused, the
// default and the configuration cannot be written, a value equal to what the
// next provider down would give is cleared rather than stored, and the whole
// batch is written in one transaction or not at all.
func (s *Settings) Set(ctx context.Context, provider, key string, changes []Change) ([]Applied, error) {
	if provider != ProviderGlobal && provider != ProviderUser {
		return nil, ErrReadOnlyProvider
	}
	if provider == ProviderGlobal {
		key = ""
	}
	currentRaw, err := s.store.Values(ctx, provider, key)
	if err != nil {
		return nil, err
	}
	current, err := s.open(provider, key, currentRaw)
	if err != nil {
		return nil, err
	}
	next := make(map[string]string, len(current))
	for k, v := range current {
		next[k] = v
	}
	lists := map[string]bool{}
	for _, c := range changes {
		def, index, ok := s.defs.Lookup(c.Name)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrUnknownSetting, c.Name)
		}
		if !def.Allows(provider) || def.Kind == KindMap {
			return nil, fmt.Errorf("%w: %s under %s", ErrProviderNotAllow, c.Name, provider)
		}
		if def.List != "" {
			if index < 0 {
				return nil, fmt.Errorf("%w: %s", ErrUnknownSetting, c.Name)
			}
			if s.configHasItem(def.List, index) {
				return nil, fmt.Errorf("%w: %s", ErrLocked, c.Name)
			}
			lists[def.List] = true
		}
		if c.Value == nil {
			delete(next, c.Name)
			continue
		}
		v, err := def.Normalize(*c.Value)
		if err != nil {
			return nil, &InvalidError{Name: c.Name, Reason: err.Error()}
		}
		// ABP: an inherited value equal to its fallback is not stored. A list
		// item's field is kept as given: the item is made of its fields.
		if !def.NotInherited && def.List == "" {
			if fb, ok := s.fallback(def, index, provider); ok && strings.EqualFold(fb, v) && !def.Encrypted {
				delete(next, c.Name)
				continue
			}
		}
		next[c.Name] = v
	}
	if provider == ProviderGlobal {
		for list := range lists {
			before := s.itemsWith(list, current)
			after := s.itemsWith(list, next)
			if s.CanRemove != nil {
				for _, it := range removedItems(before, after) {
					if err := s.CanRemove(ctx, list, it); err != nil {
						return nil, err
					}
				}
			}
			if v := s.Validators[list]; v != nil {
				if err := v(after); err != nil {
					return nil, err
				}
			}
		}
	}
	set := map[string]string{}
	var clear []string
	var applied []Applied
	names := map[string]bool{}
	for k := range current {
		names[k] = true
	}
	for k := range next {
		names[k] = true
	}
	var order []string
	for k := range names {
		order = append(order, k)
	}
	sort.Strings(order)
	for _, name := range order {
		from, hadFrom := current[name]
		to, hasTo := next[name]
		if hadFrom == hasTo && from == to {
			continue
		}
		def, _, _ := s.defs.Lookup(name)
		applied = append(applied, Applied{Name: name, From: from, To: to, HadFrom: hadFrom, HasTo: hasTo, Secret: def.Secret})
		if !hasTo {
			clear = append(clear, name)
			continue
		}
		stored := to
		if def.Encrypted && to != "" {
			if s.crypt == nil {
				return nil, fmt.Errorf("setting: %s is encrypted and no key is configured", name)
			}
			if stored, err = s.crypt.seal(name, provider, key, to); err != nil {
				return nil, err
			}
		}
		set[name] = stored
	}
	if len(applied) == 0 {
		return nil, nil
	}
	if err := s.store.Apply(ctx, provider, key, set, clear); err != nil {
		return nil, err
	}
	if provider == ProviderGlobal {
		if err := s.Refresh(ctx); err != nil {
			return applied, err
		}
	}
	return applied, nil
}

// fallback is what the providers below one would give: ABP compares a new
// value with it.
func (s *Settings) fallback(def Definition, index int, provider string) (string, bool) {
	below := false
	global := s.globalValues()
	for _, p := range providerOrder {
		if p == provider {
			below = true
			continue
		}
		if !below || !def.Allows(p) {
			continue
		}
		switch p {
		case ProviderGlobal:
			if v, ok := global[def.Name]; ok && index < 0 {
				return v, true
			}
		case ProviderConfig:
			if v, ok := s.config[def.Name]; ok && index < 0 {
				return v, true
			}
		case ProviderDefault:
			if def.HasDefault {
				return def.Default, true
			}
		}
	}
	return "", false
}

func removedItems(before, after []Item) []Item {
	still := map[int]bool{}
	for _, it := range after {
		still[it.Index] = true
	}
	var out []Item
	for _, it := range before {
		if !still[it.Index] {
			out = append(out, it)
		}
	}
	return out
}
