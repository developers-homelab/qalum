package identity

import (
	"context"
	"errors"
	"sort"
	"strings"
	"testing"
)

// permission_test.go covers the shape of AUTH-070: grants are one flat
// (permission, provider, key), resolving them is two steps -- every provider
// names the caller's keys, then the grants of all of them are read at once --
// and checking and granting follow ABP's PermissionChecker and
// PermissionManager.

type fakeProvider struct {
	name    string
	keys    map[string][]string // principal -> keys
	holders map[string][]string // key -> principals
	exists  map[string]bool
}

func (f fakeProvider) Name() string { return f.name }

func (f fakeProvider) Keys(_ context.Context, principalID string) ([]string, error) {
	return f.keys[principalID], nil
}

func (f fakeProvider) Principals(_ context.Context, keys []string, _ Status) ([]string, error) {
	var out []string
	for _, k := range keys {
		out = append(out, f.holders[k]...)
	}
	return out, nil
}

func (f fakeProvider) KeyExists(_ context.Context, key string) (bool, error) {
	return f.exists[key], nil
}

type fakeGrants struct {
	grants []PermissionGrant
	reads  int
	writes int
}

func (f *fakeGrants) GrantedTo(_ context.Context, keys ProviderKeys) ([]PermissionGrant, error) {
	f.reads++
	var out []PermissionGrant
	for _, g := range f.grants {
		for _, k := range keys[g.Provider] {
			if k == g.ProviderKey {
				out = append(out, g)
			}
		}
	}
	return out, nil
}

func (f *fakeGrants) GrantsOf(_ context.Context, provider string) ([]PermissionGrant, error) {
	var out []PermissionGrant
	for _, g := range f.grants {
		if g.Provider == provider {
			out = append(out, g)
		}
	}
	return out, nil
}

func (f *fakeGrants) HoldersOf(_ context.Context, perm Permission) ([]PermissionGrant, error) {
	var out []PermissionGrant
	for _, g := range f.grants {
		if g.Permission == perm {
			out = append(out, g)
		}
	}
	return out, nil
}

func (f *fakeGrants) SetGrants(_ context.Context, provider, key string, grant, revoke []Permission) error {
	f.writes++
	drop := map[Permission]bool{}
	for _, p := range revoke {
		drop[p] = true
	}
	var kept []PermissionGrant
	for _, g := range f.grants {
		if g.Provider == provider && g.ProviderKey == key && drop[g.Permission] {
			continue
		}
		kept = append(kept, g)
	}
	for _, p := range grant {
		kept = append(kept, PermissionGrant{Permission: p, Provider: provider, ProviderKey: key})
	}
	f.grants = kept
	return nil
}

// withDefinitions swaps the shipped definitions for the length of a test.
func withDefinitions(t *testing.T, edit func(defs []PermissionDefinition) []PermissionDefinition) {
	t.Helper()
	saved := permissionDefinitions
	permissionDefinitions = edit(append([]PermissionDefinition(nil), saved...))
	t.Cleanup(func() { permissionDefinitions = saved })
}

func TestPermissionsAreTheGrantsOfEveryProvidersKeysReadAtOnce(t *testing.T) {
	grants := &fakeGrants{grants: []PermissionGrant{
		{PermTunnelsRead, ProviderRole, "viewer"},
		{PermAuditRead, ProviderUser, "p1"},
		{PermUsersDelete, ProviderRole, "admin-like"},
	}}
	p := &Permissions{Grants: grants, Providers: []PermissionValueProvider{
		fakeProvider{name: ProviderRole, keys: map[string][]string{"p1": {"viewer"}}},
		fakeProvider{name: ProviderUser, keys: map[string][]string{"p1": {"p1"}}},
	}}
	set, err := p.PermissionsOf(context.Background(), "p1")
	if err != nil {
		t.Fatal(err)
	}
	if got := set.Sorted(); len(got) != 2 || !set.Has(PermTunnelsRead) || !set.Has(PermAuditRead) {
		t.Errorf("permissions = %v, want tunnels:read from the role and audit:read granted to the account", got)
	}
	if grants.reads != 1 {
		t.Errorf("the grants were read %d times, want once for every provider together", grants.reads)
	}
}

func TestACallerWithNoKeysHoldsNothingAndCostsNoRead(t *testing.T) {
	grants := &fakeGrants{grants: []PermissionGrant{{PermTunnelsRead, ProviderRole, "user"}}}
	p := &Permissions{Grants: grants, Providers: []PermissionValueProvider{fakeProvider{name: ProviderRole}}}
	set, err := p.PermissionsOf(context.Background(), "nobody")
	if err != nil {
		t.Fatal(err)
	}
	if len(set) != 0 || grants.reads != 0 {
		t.Errorf("permissions = %v after %d reads, want none after none", set.Sorted(), grants.reads)
	}
}

// ABP's PermissionChecker: an undefined permission, a disabled one, and one
// granted through a provider its definition does not list all answer no.
func TestOnlyADefinedEnabledPermissionUnderAnAllowedProviderCounts(t *testing.T) {
	withDefinitions(t, func(defs []PermissionDefinition) []PermissionDefinition {
		for i := range defs {
			switch defs[i].Name {
			case PermAuditRead:
				defs[i].Disabled = true
			case PermAuditExport:
				defs[i].Providers = []string{ProviderRole}
			}
		}
		return defs
	})
	grants := &fakeGrants{grants: []PermissionGrant{
		{"retired:thing", ProviderUser, "p1"},
		{PermAuditRead, ProviderUser, "p1"},
		{PermAuditExport, ProviderUser, "p1"},
		{PermTunnelsRead, ProviderUser, "p1"},
	}}
	p := &Permissions{Grants: grants, Providers: []PermissionValueProvider{
		fakeProvider{name: ProviderUser, keys: map[string][]string{"p1": {"p1"}}},
	}}
	set, err := p.PermissionsOf(context.Background(), "p1")
	if err != nil {
		t.Fatal(err)
	}
	if got := set.Sorted(); len(got) != 1 || !set.Has(PermTunnelsRead) {
		t.Errorf("permissions = %v, want tunnels:read alone", got)
	}
}

func TestCountPrincipalsWithPermissionCountsAPersonOnceAcrossProviders(t *testing.T) {
	grants := &fakeGrants{grants: []PermissionGrant{
		{PermRolesAssign, ProviderRole, "admin"},
		{PermRolesAssign, ProviderUser, "p2"},
		// A provider this server does not have: nobody can hold it.
		{PermRolesAssign, "retired", "x"},
	}}
	p := &Permissions{Grants: grants, Providers: []PermissionValueProvider{
		fakeProvider{name: ProviderRole, holders: map[string][]string{"admin": {"p1", "p2"}}},
		fakeProvider{name: ProviderUser, holders: map[string][]string{"p2": {"p2"}}},
	}}
	ctx := context.Background()
	n, err := p.CountPrincipalsWithPermission(ctx, PermRolesAssign, StatusActive)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Errorf("holders = %d, want 2: p2 holds it twice and is one person", n)
	}
	n, err = p.CountPrincipalsWithPermissionExcept(ctx, PermRolesAssign, StatusActive,
		[]PermissionGrant{{PermRolesAssign, ProviderRole, "admin"}})
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("holders without the admin role's grant = %d, want p2 alone", n)
	}
}

// ABP's PermissionManager.SetAsync: an undefined permission is skipped, a
// disabled one or one the provider may not grant is refused, and only what
// differs from the stored grants is written.
func TestSetGrantsWritesOnlyTheChangesAndRefusesWhatCannotBeGranted(t *testing.T) {
	withDefinitions(t, func(defs []PermissionDefinition) []PermissionDefinition {
		for i := range defs {
			switch defs[i].Name {
			case PermAuditExport:
				defs[i].Disabled = true
			case PermSettingsWrite:
				defs[i].Providers = []string{ProviderRole}
			}
		}
		return defs
	})
	grants := &fakeGrants{grants: []PermissionGrant{{PermTunnelsRead, ProviderUser, "p1"}}}
	p := &Permissions{Grants: grants, Providers: []PermissionValueProvider{fakeProvider{name: ProviderUser}}}
	ctx := context.Background()

	applied, err := p.SetGrants(ctx, ProviderUser, "p1", []GrantChange{
		{PermTunnelsRead, true}, {PermAuditRead, true}, {"retired:thing", true}, {PermTunnelsClose, false},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(applied) != 1 || applied[0] != (GrantChange{PermAuditRead, true}) {
		t.Errorf("applied = %v, want only audit:read granted", applied)
	}
	if _, err := p.SetGrants(ctx, ProviderUser, "p1", []GrantChange{{PermAuditExport, true}}); !errors.Is(err, ErrPermissionDisabled) {
		t.Errorf("granting a disabled permission: err = %v, want ErrPermissionDisabled", err)
	}
	if _, err := p.SetGrants(ctx, ProviderUser, "p1", []GrantChange{{PermSettingsWrite, true}}); !errors.Is(err, ErrProviderNotAllowed) {
		t.Errorf("granting through a provider the definition does not list: err = %v, want ErrProviderNotAllowed", err)
	}
	if _, err := p.SetGrants(ctx, "team", "ops", []GrantChange{{PermTunnelsRead, true}}); !errors.Is(err, ErrUnknownProvider) {
		t.Errorf("granting through a provider the server does not have: err = %v, want ErrUnknownProvider", err)
	}
	writes := grants.writes
	if applied, err := p.SetGrants(ctx, ProviderUser, "p1", []GrantChange{{PermAuditRead, true}}); err != nil || applied != nil {
		t.Errorf("granting what is held: applied = %v, err = %v; want nothing", applied, err)
	}
	if grants.writes != writes {
		t.Error("a request that changes nothing wrote to the store")
	}
}

// For an account, ABP lists a permission held through one of its roles as
// granted, naming the role: the console shows where a permission comes from.
func TestTheGrantsOfAnAccountNameTheRolesTheyComeFrom(t *testing.T) {
	grants := &fakeGrants{grants: []PermissionGrant{
		{PermTunnelsRead, ProviderRole, "user"},
		{PermTunnelsRead, ProviderUser, "p1"},
		{PermAuditRead, ProviderUser, "p1"},
		{PermUsersRead, ProviderRole, "admin"},
	}}
	p := &Permissions{Grants: grants, Providers: []PermissionValueProvider{
		fakeProvider{name: ProviderRole, keys: map[string][]string{"p1": {"user"}}},
		fakeProvider{name: ProviderUser, keys: map[string][]string{"p1": {"p1"}}},
	}}
	infos, err := p.GrantInfoOf(context.Background(), ProviderUser, "p1")
	if err != nil {
		t.Fatal(err)
	}
	byName := map[Permission]GrantInfo{}
	for _, i := range infos {
		byName[i.Definition.Name] = i
	}
	if len(infos) != len(PermissionDefinitions()) {
		t.Errorf("listed %d permissions, want every enabled definition (%d)", len(infos), len(PermissionDefinitions()))
	}
	if got := byName[PermTunnelsRead].GrantedBy; len(got) != 2 {
		t.Errorf("tunnels:read granted by %v, want the user role and the account", got)
	}
	if !byName[PermAuditRead].Granted || byName[PermUsersRead].Granted {
		t.Errorf("audit:read granted = %v, users:read granted = %v; want true, false",
			byName[PermAuditRead].Granted, byName[PermUsersRead].Granted)
	}
}

func TestPermissionDefinitionsAreUniqueGroupedAndScoped(t *testing.T) {
	known := map[string]bool{
		GroupTunnels: true, GroupAPIKeys: true, GroupDeviceKeys: true, GroupUsers: true, GroupRoles: true,
		GroupIdentities: true, GroupRemote: true, GroupAudit: true, GroupSettings: true,
	}
	providers := map[string]bool{ProviderRole: true, ProviderUser: true}
	seen := map[Permission]PermissionDefinition{}
	closed := map[string]bool{}
	last := ""
	for _, d := range PermissionDefinitions() {
		if _, dup := seen[d.Name]; dup {
			t.Errorf("%s is defined twice", d.Name)
		}
		if !known[d.Group] {
			t.Errorf("%s is in group %q, which is not one of the groups", d.Name, d.Group)
		}
		// A group's definitions are listed together, so the console can show
		// them in order without sorting.
		if d.Group != last {
			if closed[d.Group] {
				t.Errorf("%s reopens group %q after another group", d.Name, d.Group)
			}
			closed[last] = true
			last = d.Group
		}
		switch d.Scope {
		case ScopeOwn, ScopeAny, ScopeSystem:
		default:
			t.Errorf("%s has scope %q", d.Name, d.Scope)
		}
		// AUTH-073: the .any form reaches everyone's rows.
		if strings.HasSuffix(string(d.Name), ".any") && d.Scope != ScopeAny {
			t.Errorf("%s ends in .any but its scope is %q", d.Name, d.Scope)
		}
		// A parent is defined first, in the same group, and is not itself a
		// child: the console draws one level of nesting.
		if d.Parent != "" {
			parent, ok := seen[d.Parent]
			switch {
			case !ok:
				t.Errorf("%s names parent %s, which is not defined before it", d.Name, d.Parent)
			case parent.Group != d.Group:
				t.Errorf("%s is in %q but its parent %s is in %q", d.Name, d.Group, d.Parent, parent.Group)
			case parent.Parent != "":
				t.Errorf("%s's parent %s has a parent of its own", d.Name, d.Parent)
			}
		}
		for _, p := range d.Providers {
			if !providers[p] {
				t.Errorf("%s lists provider %q, which the server does not have", d.Name, p)
			}
		}
		if !d.Enabled() {
			t.Errorf("%s ships disabled", d.Name)
		}
		seen[d.Name] = d
	}
	// Every .any has its bare counterpart: the narrower form exists first.
	for p := range seen {
		if bare := Permission(strings.TrimSuffix(string(p), ".any")); bare != p {
			if _, ok := seen[bare]; !ok {
				t.Errorf("%s is defined without %s", p, bare)
			}
		}
	}
}

func TestTheAdminRoleHoldsEveryDefinitionAndTheUserRoleWhatIsMarked(t *testing.T) {
	held := map[string][]string{}
	for _, g := range BuiltinRoleGrants() {
		if g.Provider != ProviderRole {
			t.Fatalf("a built-in grant is under provider %q", g.Provider)
		}
		held[g.ProviderKey] = append(held[g.ProviderKey], string(g.Permission))
	}
	var all, marked []string
	for _, d := range PermissionDefinitions() {
		all = append(all, string(d.Name))
		if d.UserRole {
			marked = append(marked, string(d.Name))
		}
	}
	for _, xs := range [][]string{all, marked, held[RoleAdmin], held[RoleUser]} {
		sort.Strings(xs)
	}
	if strings.Join(held[RoleAdmin], ",") != strings.Join(all, ",") {
		t.Errorf("admin holds %v, want every definition %v", held[RoleAdmin], all)
	}
	if strings.Join(held[RoleUser], ",") != strings.Join(marked, ",") {
		t.Errorf("user holds %v, want the marked ones %v", held[RoleUser], marked)
	}
}
