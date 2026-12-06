package oidc

import (
	"reflect"
	"testing"
)

func TestEvaluateGroups(t *testing.T) {
	claims := map[string]interface{}{
		"groups":                []interface{}{"staff", "Domain Admins"},
		"single":                "ops",
		"realm_access":          map[string]interface{}{"roles": []interface{}{"qalum-admin"}},
		"https://x.test/groups": []interface{}{"url-claim"},
	}
	for _, tc := range []struct {
		name string
		cfg  ProviderConfig
		want GroupAccess
	}{
		{"no group settings allows everyone and manages nothing", ProviderConfig{}, GroupAccess{Allowed: true}},
		{"member of an allowed group", ProviderConfig{AllowedGroups: []string{"staff"}}, GroupAccess{Allowed: true}},
		{"in none of the allowed groups is refused", ProviderConfig{AllowedGroups: []string{"contractors"}}, GroupAccess{}},
		{"admin group match", ProviderConfig{AdminGroups: []string{"Domain Admins"}}, GroupAccess{Allowed: true, Admin: true, AdminManaged: true}},
		{"admin groups listed but not matched still manage the role", ProviderConfig{AdminGroups: []string{"root"}}, GroupAccess{Allowed: true, AdminManaged: true}},
		{"a single-string claim", ProviderConfig{GroupsClaim: "single", AllowedGroups: []string{"ops"}}, GroupAccess{Allowed: true}},
		{"a dotted path into nested claims", ProviderConfig{GroupsClaim: "realm_access.roles", AdminGroups: []string{"qalum-admin"}}, GroupAccess{Allowed: true, Admin: true, AdminManaged: true}},
		{"a claim name that is a URL", ProviderConfig{GroupsClaim: "https://x.test/groups", AllowedGroups: []string{"url-claim"}}, GroupAccess{Allowed: true}},
		{"a missing claim is in no group", ProviderConfig{GroupsClaim: "absent", AllowedGroups: []string{"staff"}}, GroupAccess{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := tc.cfg
			if got := EvaluateGroups(&cfg, claims); got != tc.want {
				t.Fatalf("EvaluateGroups = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestCleanList(t *testing.T) {
	got := CleanList([]string{" a ", "", "b", "a", "  "})
	if want := []string{"a", "b"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("CleanList = %v, want %v", got, want)
	}
}
