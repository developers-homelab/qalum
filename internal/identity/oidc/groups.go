package oidc

import "strings"

// DefaultGroupsClaim is the claim read when a provider lists groups but names
// no claim: it is what most providers call it.
const DefaultGroupsClaim = "groups"

// GroupAccess is what a provider's group settings make of one sign-in.
type GroupAccess struct {
	// Allowed is false when the provider restricts sign-in to some groups and
	// the account is in none of them.
	Allowed bool
	// Admin is true when the account is in one of the provider's admin groups.
	Admin bool
	// AdminManaged is true when the provider lists admin groups at all, so a
	// sign-in outside them must withdraw an admin role the groups once granted.
	AdminManaged bool
}

// EvaluateGroups applies cfg's group settings to the claims of a verified ID
// token. A provider that lists no groups allows everyone and manages nothing.
func EvaluateGroups(cfg *ProviderConfig, raw map[string]interface{}) GroupAccess {
	out := GroupAccess{Allowed: true}
	if cfg == nil || (len(cfg.AllowedGroups) == 0 && len(cfg.AdminGroups) == 0) {
		return out
	}
	groups := groupsOf(raw, cfg.GroupsClaim)
	if len(cfg.AllowedGroups) > 0 {
		out.Allowed = intersects(groups, cfg.AllowedGroups)
	}
	if len(cfg.AdminGroups) > 0 {
		out.AdminManaged = true
		out.Admin = intersects(groups, cfg.AdminGroups)
	}
	return out
}

// groupsOf reads a list of strings from the claim. A claim can be a JSON array
// or a single string. The name is tried as a whole first, since some claim names
// are URLs that contain dots, and then as a dotted path into nested objects
// (realm_access.roles).
func groupsOf(raw map[string]interface{}, name string) []string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = DefaultGroupsClaim
	}
	v, ok := raw[name]
	if !ok {
		var cur interface{} = raw
		for _, part := range strings.Split(name, ".") {
			m, isMap := cur.(map[string]interface{})
			if !isMap {
				return nil
			}
			if cur, ok = m[part]; !ok {
				return nil
			}
		}
		v = cur
	}
	switch t := v.(type) {
	case string:
		return []string{t}
	case []interface{}:
		out := make([]string, 0, len(t))
		for _, e := range t {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func intersects(have, want []string) bool {
	for _, h := range have {
		for _, w := range want {
			if h == w {
				return true
			}
		}
	}
	return false
}

// CleanList trims entries, drops blanks and duplicates, and keeps order.
func CleanList(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}
