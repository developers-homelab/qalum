package domain

import (
	"bytes"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
)

var oidcProviderIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

// NormalizeScopes splits and deduplicates OIDC scopes while preserving order.
// Always returns a non-nil slice.
func NormalizeScopes(scopes []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, raw := range scopes {
		for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
			return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
		}) {
			s := strings.TrimSpace(part)
			if s == "" || seen[s] {
				continue
			}
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// EnsureOpenIDScopes returns scopes prefixed with "openid" if not already present.
func EnsureOpenIDScopes(scopes []string) []string {
	norm := NormalizeScopes(scopes)
	if len(norm) == 0 {
		return []string{"openid", "profile", "email"}
	}
	if !slices.Contains(norm, "openid") {
		norm = append([]string{"openid"}, norm...)
	}
	return norm
}

// CleanStringList trims whitespace and removes empty/duplicate entries.
// Always returns a non-nil slice so JSON marshals as [] rather than null.
func CleanStringList(in []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, raw := range in {
		s := strings.TrimSpace(raw)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func nonNilStringList(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

// ValidateOIDCProviderID enforces Qalum's canonical provider ID format:
// lowercase ASCII letters, digits, underscores, or hyphens, starting with an
// alphanumeric character, 1..63 characters (disallowing ":" and uppercase).
func ValidateOIDCProviderID(id string) error {
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("%w: provider id is required", contracts.ErrInvalid)
	}
	if !oidcProviderIDRe.MatchString(id) {
		return fmt.Errorf("%w: provider id must match ^[a-z0-9][a-z0-9_-]{0,62}$", contracts.ErrInvalid)
	}
	return nil
}

// ValidateOIDCProviderInput validates a UI-created/updated OIDC provider input.
func ValidateOIDCProviderInput(in contracts.OIDCProviderInput) error {
	if err := ValidateOIDCProviderID(in.ID); err != nil {
		return err
	}
	issuer := strings.TrimSpace(in.Issuer)
	if issuer == "" {
		return fmt.Errorf("%w: issuer is required", contracts.ErrInvalid)
	}
	u, err := url.Parse(issuer)
	if err != nil || u.Host == "" || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return fmt.Errorf("%w: issuer must be a valid http(s) URL", contracts.ErrInvalid)
	}
	if strings.TrimSpace(in.ClientID) == "" {
		return fmt.Errorf("%w: client_id is required", contracts.ErrInvalid)
	}
	reg := strings.ToLower(strings.TrimSpace(in.Registration))
	switch reg {
	case "", "auto", "approval", "disabled":
	default:
		return fmt.Errorf("%w: registration must be auto, approval, disabled, or empty", contracts.ErrInvalid)
	}
	if ca := strings.TrimSpace(in.CAPEM); ca != "" {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(ca)) {
			return fmt.Errorf("%w: ca_pem does not contain any valid PEM certificates", contracts.ErrInvalid)
		}
	}
	return nil
}

// MergeOIDCProviders combines read-only config providers (first, in config
// order) with ALL UI-managed DB providers. A UI provider whose ID shadows a
// config provider is retained with Active=false and
// InactiveReason="shadowed_by_config" so operators can inspect, edit, or delete
// it from the console.
func MergeOIDCProviders(configProviders, uiProviders []contracts.OIDCProviderView) []contracts.OIDCProviderView {
	out := make([]contracts.OIDCProviderView, 0, len(configProviders)+len(uiProviders))
	seen := make(map[string]bool, len(configProviders))
	for _, p := range configProviders {
		p.Source = contracts.OIDCSourceConfig
		p.Editable = false
		p.Enabled = true
		p.Active = true
		p.InactiveReason = ""
		p.Scopes = nonNilStringList(p.Scopes)
		p.AllowedGroups = nonNilStringList(p.AllowedGroups)
		p.AdminGroups = nonNilStringList(p.AdminGroups)
		seen[p.ID] = true
		out = append(out, p)
	}
	for _, p := range uiProviders {
		p.Source = contracts.OIDCSourceUI
		p.Editable = true
		p.Scopes = nonNilStringList(p.Scopes)
		p.AllowedGroups = nonNilStringList(p.AllowedGroups)
		p.AdminGroups = nonNilStringList(p.AdminGroups)
		switch {
		case seen[p.ID]:
			p.Active = false
			p.InactiveReason = "shadowed_by_config"
		case !p.Enabled:
			p.Active = false
			p.InactiveReason = "disabled"
		default:
			p.Active = true
			p.InactiveReason = ""
		}
		out = append(out, p)
	}
	return out
}

// CheckNotLastLoginMethod enforces ErrOIDCLockout: when local accounts are
// disabled, mutating (disabling or deleting) a UI provider MUST leave at least
// one active provider available for sign-in.
func CheckNotLastLoginMethod(localAccountsEnabled bool, all []contracts.OIDCProviderView, targetID string, nextEnabled bool) error {
	if localAccountsEnabled {
		return nil
	}
	activeCount := 0
	for _, p := range all {
		if p.ID == targetID && p.Source == contracts.OIDCSourceUI {
			if nextEnabled && p.InactiveReason != "shadowed_by_config" {
				activeCount++
			}
			continue
		}
		if p.Active {
			activeCount++
		}
	}
	if activeCount == 0 {
		return contracts.ErrOIDCLockout
	}
	return nil
}

// MatchesAnyGroup reports whether userGroups intersects wantedGroups.
func MatchesAnyGroup(userGroups, wantedGroups []string) bool {
	if len(wantedGroups) == 0 {
		return false
	}
	set := make(map[string]struct{}, len(userGroups))
	for _, g := range userGroups {
		if s := strings.TrimSpace(g); s != "" {
			set[s] = struct{}{}
		}
	}
	for _, w := range wantedGroups {
		if _, ok := set[strings.TrimSpace(w)]; ok {
			return true
		}
	}
	return false
}

func lookupClaimRaw(claims map[string]json.RawMessage, key string) (json.RawMessage, bool) {
	key = strings.TrimSpace(key)
	if key == "" || len(claims) == 0 {
		return nil, false
	}
	if raw, ok := claims[key]; ok {
		return raw, true
	}
	if !strings.Contains(key, ".") {
		return nil, false
	}
	parts := strings.Split(key, ".")
	cur := claims
	for i, part := range parts {
		if part == "" {
			return nil, false
		}
		raw, ok := cur[part]
		if !ok {
			return nil, false
		}
		if i == len(parts)-1 {
			return raw, true
		}
		var next map[string]json.RawMessage
		if err := json.Unmarshal(raw, &next); err != nil || next == nil {
			return nil, false
		}
		cur = next
	}
	return nil, false
}

// ExtractNestedStringSliceClaim extracts a string slice (or single string) from
// claims using key. It checks literal claims[key] first, then traverses dotted
// nested JSON object paths (e.g. "realm_access.roles") segment-by-segment.
func ExtractNestedStringSliceClaim(claims map[string]json.RawMessage, key string) []string {
	raw, ok := lookupClaimRaw(claims, key)
	if !ok {
		return []string{}
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return []string{}
	}
	var list []string
	if err := json.Unmarshal(trimmed, &list); err == nil {
		return CleanStringList(list)
	}
	var single string
	if err := json.Unmarshal(trimmed, &single); err == nil {
		single = strings.TrimSpace(single)
		if single == "" {
			return []string{}
		}
		return []string{single}
	}
	return []string{}
}

func rawClaimScalarMatches(raw json.RawMessage, want string) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return false
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		return s == want
	}
	var b bool
	if err := json.Unmarshal(trimmed, &b); err == nil {
		return strconv.FormatBool(b) == want
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err == nil {
		if num, ok := v.(json.Number); ok {
			return num.String() == want
		}
	}
	return false
}

// ClaimMatches reports whether claims[key] (literal or dotted nested path)
// matches want as a string, boolean ("true"/"false"), JSON number, or member
// of a JSON array.
func ClaimMatches(claims map[string]json.RawMessage, key, want string) bool {
	raw, ok := lookupClaimRaw(claims, key)
	if !ok {
		return false
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return false
	}
	if rawClaimScalarMatches(trimmed, want) {
		return true
	}
	var list []json.RawMessage
	if err := json.Unmarshal(trimmed, &list); err == nil {
		for _, elem := range list {
			if rawClaimScalarMatches(elem, want) {
				return true
			}
		}
	}
	return false
}

// MatchesAllowedClaims reports whether every (key, want) requirement in allowed
// is satisfied by claims. An empty allowed map permits all claims.
func MatchesAllowedClaims(claims map[string]json.RawMessage, allowed map[string]string) bool {
	for k, want := range allowed {
		if !ClaimMatches(claims, k, want) {
			return false
		}
	}
	return true
}
