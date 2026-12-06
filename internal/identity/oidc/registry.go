package oidc

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Sources an OIDC provider can come from. A provider from the config file or
// the environment is read-only: changing it means changing the deployment, and
// a console that could edit it would be a second, silently diverging copy.
const (
	SourceConfig = "config"
	SourceUI     = "ui"
)

// Why a console-owned provider is not offered at sign-in.
const (
	InactiveDisabled = "disabled"
	InactiveShadowed = "shadowed_by_config"
)

var (
	ErrInvalid  = errors.New("oidc provider: invalid")
	ErrConflict = errors.New("oidc provider: conflict")
	ErrNotFound = errors.New("oidc provider: not found")
	// ErrReadOnly is returned for any change to a provider the deployment
	// configuration owns.
	ErrReadOnly = errors.New("oidc provider: defined by the server configuration and read-only")
	// ErrLockout refuses a change that would leave nobody a way to sign in to
	// the console.
	ErrLockout = errors.New("oidc provider: this would leave no way to sign in")
)

// Record is a console-owned provider as stored.
type Record struct {
	ID           string
	DisplayName  string
	Issuer       string
	ClientID     string
	ClientSecret string // plaintext in memory only; sealed by the store
	Enabled      bool
	// Scopes are what the sign-in asks for, as the user wrote them; empty means
	// the default (openid profile email).
	Scopes []string
	// Group settings; see ProviderConfig.
	GroupsClaim   string
	AllowedGroups []string
	AdminGroups   []string
	// Registration is this provider's own answer to "what happens to a sign-in
	// that matches nobody" (auto, approval or disabled); empty defers to the
	// deployment's identity.registration.
	Registration string
	// CAPEM is a PEM bundle trusted for this provider's TLS, for an IdP signed by
	// a private CA. InsecureSkipVerify turns certificate checking off for this
	// provider alone.
	CAPEM              string
	InsecureSkipVerify bool
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

// Store persists console-owned providers.
type Store interface {
	List(ctx context.Context) ([]Record, error)
	Get(ctx context.Context, id string) (Record, error)
	Create(ctx context.Context, r Record) error
	// Update replaces every field except ID, Issuer and CreatedAt.
	Update(ctx context.Context, r Record) error
	Delete(ctx context.Context, id string) error
}

// View is one provider as the console shows it.
type View struct {
	ID            string
	DisplayName   string
	Issuer        string
	ClientID      string
	HasSecret     bool
	Source        string
	Enabled       bool
	Scopes        []string
	CAPEM         string
	GroupsClaim   string
	AllowedGroups []string
	AdminGroups   []string
	// Registration is the provider's own setting, empty when it defers to the
	// deployment's.
	Registration string
	// InsecureSkipVerify is shown, not hidden: the page flags it.
	InsecureSkipVerify bool
	// Active reports whether the provider is offered at sign-in right now.
	Active         bool
	InactiveReason string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// Input is what a create or update carries. An empty ClientSecret on update
// keeps the stored one.
type Input struct {
	ID           string
	DisplayName  string
	Issuer       string
	ClientID     string
	ClientSecret string
	Enabled      bool
	// Scopes is free text ("groups offline_access"); see ParseScopes.
	Scopes             string
	CAPEM              string
	InsecureSkipVerify bool
	GroupsClaim        string
	AllowedGroups      []string
	AdminGroups        []string
	// Registration is auto, approval, disabled or empty (use the deployment's).
	Registration string
}

// Registry joins the read-only providers from configuration with the
// console-owned ones in the store, and keeps the Manager's active set equal to
// the result.
type Registry struct {
	mgr    *Manager
	static []ProviderConfig
	store  Store
	// localAccounts is whether password sign-in exists, which decides if the
	// last OIDC provider may be removed.
	localAccounts bool

	// mu serialises writes so the lockout check and the change it guards see
	// the same state.
	mu sync.Mutex
}

var idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

// NewRegistry builds a registry. static providers get Source "config".
func NewRegistry(mgr *Manager, static []ProviderConfig, store Store, localAccounts bool) *Registry {
	fixed := make([]ProviderConfig, len(static))
	copy(fixed, static)
	return &Registry{mgr: mgr, static: fixed, store: store, localAccounts: localAccounts}
}

// LocalAccounts reports whether password sign-in is enabled.
func (r *Registry) LocalAccounts() bool { return r.localAccounts }

// Reload recomputes the active set from configuration and the store. A
// console-owned provider whose id a configured one already uses is ignored:
// configuration wins.
func (r *Registry) Reload(ctx context.Context) error {
	rows, err := r.store.List(ctx)
	if err != nil {
		return fmt.Errorf("oidc: load console providers: %w", err)
	}
	r.mgr.Replace(r.active(rows))
	return nil
}

func (r *Registry) active(rows []Record) []ProviderConfig {
	out := make([]ProviderConfig, 0, len(r.static)+len(rows))
	taken := map[string]bool{}
	for _, p := range r.static {
		p.Source = SourceConfig
		out = append(out, p)
		taken[p.ID] = true
	}
	for _, row := range rows {
		if !row.Enabled || taken[row.ID] {
			continue
		}
		out = append(out, ProviderConfig{
			ID:           row.ID,
			Issuer:       row.Issuer,
			ClientID:     row.ClientID,
			ClientSecret: row.ClientSecret,
			Labels:       map[string]string{"display": row.DisplayName},
			Source:       SourceUI,

			Scopes: row.Scopes, CAPEM: row.CAPEM, InsecureSkipVerify: row.InsecureSkipVerify,
			GroupsClaim: row.GroupsClaim, AllowedGroups: row.AllowedGroups, AdminGroups: row.AdminGroups,
			Registration: row.Registration,
		})
	}
	return out
}

// List returns every provider, configured first, each with the source it came
// from and whether it is active.
func (r *Registry) List(ctx context.Context) ([]View, error) {
	rows, err := r.store.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]View, 0, len(r.static)+len(rows))
	taken := map[string]bool{}
	for _, p := range r.static {
		taken[p.ID] = true
		out = append(out, View{
			ID: p.ID, DisplayName: displayName(p), Issuer: p.Issuer, ClientID: p.ClientID,
			HasSecret: p.ClientSecret != "", Source: SourceConfig, Enabled: true, Active: true,
			Scopes: p.Scopes, CAPEM: p.CAPEM, InsecureSkipVerify: p.InsecureSkipVerify,
			GroupsClaim: p.GroupsClaim, AllowedGroups: p.AllowedGroups, AdminGroups: p.AdminGroups,
			Registration: p.Registration,
		})
	}
	for _, row := range rows {
		v := View{
			ID: row.ID, DisplayName: row.DisplayName, Issuer: row.Issuer, ClientID: row.ClientID,
			HasSecret: row.ClientSecret != "", Source: SourceUI, Enabled: row.Enabled,
			Scopes: row.Scopes, CAPEM: row.CAPEM, InsecureSkipVerify: row.InsecureSkipVerify,
			GroupsClaim: row.GroupsClaim, AllowedGroups: row.AllowedGroups, AdminGroups: row.AdminGroups,
			Registration: row.Registration,
			CreatedAt:    row.CreatedAt, UpdatedAt: row.UpdatedAt,
		}
		switch {
		case taken[row.ID]:
			v.InactiveReason = InactiveShadowed
		case !row.Enabled:
			v.InactiveReason = InactiveDisabled
		default:
			v.Active = true
		}
		out = append(out, v)
	}
	return out, nil
}

func displayName(p ProviderConfig) string {
	if d := p.Labels["display"]; d != "" {
		return d
	}
	return p.ID
}

// Create adds a console-owned provider.
func (r *Registry) Create(ctx context.Context, in Input) (View, error) {
	if err := validate(in, true); err != nil {
		return View{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.isStatic(in.ID) {
		return View{}, fmt.Errorf("%w: %q is defined by the server configuration", ErrConflict, in.ID)
	}
	now := time.Now().UTC()
	rec := Record{
		ID: in.ID, DisplayName: strings.TrimSpace(in.DisplayName), Issuer: in.Issuer,
		ClientID: in.ClientID, ClientSecret: in.ClientSecret, Enabled: in.Enabled,
		Scopes: ParseScopes(in.Scopes), CAPEM: strings.TrimSpace(in.CAPEM),
		InsecureSkipVerify: in.InsecureSkipVerify,
		GroupsClaim:        strings.TrimSpace(in.GroupsClaim), AllowedGroups: CleanList(in.AllowedGroups), AdminGroups: CleanList(in.AdminGroups),
		Registration: normalizeRegistration(in.Registration),
		CreatedAt:    now, UpdatedAt: now,
	}
	if err := r.store.Create(ctx, rec); err != nil {
		return View{}, err
	}
	if err := r.Reload(ctx); err != nil {
		return View{}, err
	}
	return r.view(ctx, in.ID)
}

// Update changes a console-owned provider. The issuer cannot change: sign-ins
// already bound to it are keyed by (issuer, subject), so a different issuer is
// a different provider and is created as one.
func (r *Registry) Update(ctx context.Context, in Input) (View, error) {
	if err := validate(in, false); err != nil {
		return View{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.isStatic(in.ID) {
		return View{}, ErrReadOnly
	}
	cur, err := r.store.Get(ctx, in.ID)
	if err != nil {
		return View{}, err
	}
	if in.Issuer != "" && in.Issuer != cur.Issuer {
		return View{}, fmt.Errorf("%w: the issuer cannot change; delete the provider and create a new one", ErrInvalid)
	}
	if !in.Enabled && cur.Enabled {
		if err := r.checkLockout(ctx, in.ID); err != nil {
			return View{}, err
		}
	}
	cur.DisplayName = strings.TrimSpace(in.DisplayName)
	cur.ClientID = in.ClientID
	cur.Enabled = in.Enabled
	cur.Scopes = ParseScopes(in.Scopes)
	cur.CAPEM = strings.TrimSpace(in.CAPEM)
	cur.InsecureSkipVerify = in.InsecureSkipVerify
	cur.GroupsClaim = strings.TrimSpace(in.GroupsClaim)
	cur.AllowedGroups = CleanList(in.AllowedGroups)
	cur.AdminGroups = CleanList(in.AdminGroups)
	cur.Registration = normalizeRegistration(in.Registration)
	if in.ClientSecret != "" {
		cur.ClientSecret = in.ClientSecret
	}
	cur.UpdatedAt = time.Now().UTC()
	if err := r.store.Update(ctx, cur); err != nil {
		return View{}, err
	}
	if err := r.Reload(ctx); err != nil {
		return View{}, err
	}
	return r.view(ctx, in.ID)
}

// Delete removes a console-owned provider.
func (r *Registry) Delete(ctx context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.isStatic(id) {
		return ErrReadOnly
	}
	cur, err := r.store.Get(ctx, id)
	if err != nil {
		return err
	}
	if cur.Enabled {
		if err := r.checkLockout(ctx, id); err != nil {
			return err
		}
	}
	if err := r.store.Delete(ctx, id); err != nil {
		return err
	}
	return r.Reload(ctx)
}

// checkLockout refuses to take away the last way in: with local accounts off
// and no other active provider, removing this one leaves the console
// unreachable until somebody edits the deployment.
func (r *Registry) checkLockout(ctx context.Context, id string) error {
	if r.localAccounts {
		return nil
	}
	views, err := r.List(ctx)
	if err != nil {
		return err
	}
	for _, v := range views {
		if v.Active && v.ID != id {
			return nil
		}
	}
	return ErrLockout
}

func (r *Registry) isStatic(id string) bool {
	for _, p := range r.static {
		if p.ID == id {
			return true
		}
	}
	return false
}

func (r *Registry) view(ctx context.Context, id string) (View, error) {
	views, err := r.List(ctx)
	if err != nil {
		return View{}, err
	}
	for _, v := range views {
		if v.ID == id && v.Source == SourceUI {
			return v, nil
		}
	}
	return View{}, ErrNotFound
}

func validate(in Input, creating bool) error {
	if !idPattern.MatchString(in.ID) {
		return fmt.Errorf("%w: id must be lowercase letters, digits, '-' or '_' (1-63 characters)", ErrInvalid)
	}
	if strings.TrimSpace(in.ClientID) == "" {
		return fmt.Errorf("%w: client id is required", ErrInvalid)
	}
	if creating || in.Issuer != "" {
		if err := validIssuer(in.Issuer); err != nil {
			return err
		}
	}
	if len(in.DisplayName) > 100 {
		return fmt.Errorf("%w: display name is longer than 100 characters", ErrInvalid)
	}
	if ca := strings.TrimSpace(in.CAPEM); ca != "" {
		if _, err := certPool(ca); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalid, err)
		}
	}
	if !validRegistration(in.Registration) {
		return fmt.Errorf("%w: registration must be auto, approval, disabled or empty", ErrInvalid)
	}
	return nil
}

// normalizeRegistration stores the setting the way config and the page spell
// it, so a stored row never differs from another only by case or padding.
func normalizeRegistration(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// validRegistration accepts the three modes and the empty "use the
// deployment's". It repeats the identity package's list rather than importing
// it: this package is the store's side, and the console's validation must not
// depend on which layer parses first.
func validRegistration(s string) bool {
	switch normalizeRegistration(s) {
	case "", "auto", "approval", "disabled":
		return true
	}
	return false
}

// ParseScopes splits free text on whitespace and commas, dropping blanks and
// duplicates. The list is kept as written; the flow adds openid if it is absent.
func ParseScopes(s string) []string {
	var out []string
	seen := map[string]bool{}
	for _, f := range strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	}) {
		if seen[f] {
			continue
		}
		seen[f] = true
		out = append(out, f)
	}
	return out
}

// validIssuer accepts https, and http only for a loopback host, which is how a
// local IdP is run in development. Anything else would send a client secret
// and tokens in the clear.
func validIssuer(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Fragment != "" || u.RawQuery != "" {
		return fmt.Errorf("%w: issuer must be an absolute URL without query or fragment", ErrInvalid)
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		switch u.Hostname() {
		case "localhost", "127.0.0.1", "::1":
			return nil
		}
	}
	return fmt.Errorf("%w: issuer must use https (http only for localhost)", ErrInvalid)
}
