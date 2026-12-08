package domain

import (
	"crypto/x509"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
)

// NormalizeScopes splits and deduplicates OIDC scopes while preserving order.
// "openid" is kept if present and ensured when building requests.
func NormalizeScopes(scopes []string) []string {
	var out []string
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
func CleanStringList(in []string) []string {
	var out []string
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

// ValidateOIDCProviderInput validates a UI-created/updated OIDC provider input.
func ValidateOIDCProviderInput(in contracts.OIDCProviderInput) error {
	id := strings.TrimSpace(in.ID)
	if id == "" {
		return fmt.Errorf("%w: provider id is required", contracts.ErrInvalid)
	}
	if strings.ContainsAny(id, " \t\r\n/\\?#") {
		return fmt.Errorf("%w: provider id contains invalid characters", contracts.ErrInvalid)
	}
	issuer := strings.TrimSpace(in.Issuer)
	if issuer == "" {
		return fmt.Errorf("%w: issuer is required", contracts.ErrInvalid)
	}
	u, err := url.Parse(issuer)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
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
// order) with UI-managed DB providers. A UI provider whose ID shadows a config
// provider is skipped because config owns that ID.
func MergeOIDCProviders(configProviders, uiProviders []contracts.OIDCProviderView) []contracts.OIDCProviderView {
	out := make([]contracts.OIDCProviderView, 0, len(configProviders)+len(uiProviders))
	seen := make(map[string]bool, len(configProviders))
	for _, p := range configProviders {
		p.Source = contracts.OIDCSourceConfig
		p.Editable = false
		seen[p.ID] = true
		out = append(out, p)
	}
	for _, p := range uiProviders {
		if seen[p.ID] {
			continue
		}
		p.Source = contracts.OIDCSourceUI
		p.Editable = true
		out = append(out, p)
	}
	return out
}

// CheckNotLastLoginMethod enforces ErrOIDCLockout: when local accounts are
// disabled, mutating (disabling or deleting) a provider MUST leave at least one
// enabled provider available for sign-in.
func CheckNotLastLoginMethod(localAccountsEnabled bool, all []contracts.OIDCProviderView, targetID string, nextEnabled bool) error {
	if localAccountsEnabled {
		return nil
	}
	enabledCount := 0
	for _, p := range all {
		if p.ID == targetID {
			if nextEnabled {
				enabledCount++
			}
			continue
		}
		if p.Enabled {
			enabledCount++
		}
	}
	if enabledCount == 0 {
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
