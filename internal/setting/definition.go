// Package setting is Qalum's setting system (DESIGN.qalum-settings.md),
// modelled on ABP's: settings are defined in code, each value comes from the
// first provider that has one -- user, then global, then the deployment's
// configuration, then the definition's default -- and values are changed
// through a manager that knows which providers may be written.
//
// Names are the CFG-006 flat key namespace the configuration file already
// uses: `console.pollInterval`, and for a list item `domains.3.host`, its
// index a path segment of its own.
package setting

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/identity"
)

// The value providers, lowest first (ABP's D, C, G and U).
const (
	// ProviderDefault is the definition's own default value. It cannot be
	// written.
	ProviderDefault = "default"
	// ProviderConfig is the deployment's merged configuration: file,
	// environment and command line (CFG-005). It cannot be written at run
	// time.
	ProviderConfig = "config"
	// ProviderGlobal is the value an administrator stored for the whole
	// server.
	ProviderGlobal = "global"
	// ProviderUser is the value stored for one account; its key is the
	// principal ID.
	ProviderUser = "user"
)

// providerOrder lists the providers from the most specific to the least: the
// order a value is looked up in.
var providerOrder = []string{ProviderUser, ProviderGlobal, ProviderConfig, ProviderDefault}

// Kind is a setting's value type. Every value is stored as text in the
// configuration's value grammar (CFG-009).
type Kind string

const (
	KindString   Kind = "string"
	KindBool     Kind = "bool"
	KindInt      Kind = "int"
	KindDuration Kind = "duration"
	KindSize     Kind = "size"
	KindEnum     Kind = "enum"
	// KindList is a comma-separated list of scalars, replaced whole.
	KindList Kind = "list"
	// KindLines is a list whose items may hold a comma, one item per line
	// (config.ListSeparator): the OIDC group lists.
	KindLines Kind = "lines"
	// KindMap is a map; maps are file-only (CFG-011) and read-only here.
	KindMap Kind = "map"
)

// Apply says when a changed value takes effect, so the console can say so.
type Apply string

const (
	ApplyImmediately  Apply = "immediately"
	ApplyNextRequest  Apply = "next_request"
	ApplyNewToken     Apply = "new_token"
	ApplyNewSession   Apply = "new_session"
	ApplyNextSignIn   Apply = "next_sign_in"
	ApplyNextApproval Apply = "next_approval"
	ApplyNewTunnel    Apply = "new_tunnel"
	ApplyNextRun      Apply = "next_run"
	ApplyRestart      Apply = "restart"
)

// The console pages (groups) a definition belongs to.
const (
	GroupSecurity   = "security"
	GroupMyRemote   = "my-remote"
	GroupConsole    = "console"
	GroupIdentity   = "identity"
	GroupOIDC       = "oidc"
	GroupRemote     = "remote"
	GroupTunnels    = "tunnels"
	GroupLimits     = "limits"
	GroupAudit      = "audit"
	GroupDeployment = "deployment"
)

// The lists whose items are settings of their own.
const (
	ListDomains   = "domains"
	ListProviders = "identity.providers"
)

// Definition is one setting, ABP's SettingDefinition.
type Definition struct {
	// Name is the flat key. A list item's field is "<list>.<n>.<field>".
	Name string
	Kind Kind
	// Default is the definition's own value (ABP's DefaultValue); HasDefault
	// is false where there is none.
	Default    string
	HasDefault bool
	Enum       []string
	// Providers lists the providers that may hold a value for it; never
	// empty here, unlike ABP, so that every definition says so explicitly.
	Providers []string
	// NotInherited is ABP's IsInherited = false.
	NotInherited bool
	// Encrypted values are sealed at rest (ABP's IsEncrypted).
	Encrypted bool
	// Secret values never leave the server: the console only learns whether
	// one is set.
	Secret bool
	// Group is the console page.
	Group string
	Apply Apply
	// List names the list this definition is a field of, "" for none.
	List string
	// ManagePermission opens the global value, and the value of an account
	// other than the caller's own.
	ManagePermission identity.Permission
	// SelfPermission lets an account change its own user value; "" means it
	// cannot.
	SelfPermission identity.Permission
	// ManagedBy names the feature whose own endpoint changes this setting,
	// because the change has effects of its own (revoking Remote pairings,
	// reloading sign-in providers). The generic setting endpoint refuses it.
	ManagedBy string
	validate  func(string) error
}

// Allows reports whether a provider may hold a value for the setting.
func (d Definition) Allows(provider string) bool {
	for _, p := range d.Providers {
		if p == provider {
			return true
		}
	}
	return false
}

// Writable reports whether any provider that can be written at run time may
// hold a value.
func (d Definition) Writable() bool {
	return d.Kind != KindMap && (d.Allows(ProviderGlobal) || d.Allows(ProviderUser))
}

// Normalize checks a value against the definition and returns it in the
// value grammar's canonical form.
func (d Definition) Normalize(v string) (string, error) {
	v = strings.TrimSpace(v)
	var out string
	switch d.Kind {
	case KindString:
		out = v
	case KindBool:
		switch strings.ToLower(v) {
		case "true", "false":
			out = strings.ToLower(v)
		default:
			return "", fmt.Errorf("must be true or false")
		}
	case KindInt:
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return "", fmt.Errorf("must be a whole number, 0 or more")
		}
		out = strconv.Itoa(n)
	case KindDuration:
		dur, err := time.ParseDuration(v)
		if err != nil || dur < 0 {
			return "", fmt.Errorf("must be a duration such as 30s, 5m or 72h")
		}
		out = config.FormatDuration(dur)
	case KindSize:
		b, err := config.ParseByteSize(v)
		if err != nil {
			return "", fmt.Errorf("must be a size such as 64KiB or 32MiB")
		}
		out = b.String()
	case KindEnum:
		for _, e := range d.Enum {
			if strings.EqualFold(v, e) {
				out = e
			}
		}
		if out == "" {
			return "", fmt.Errorf("must be one of %s", strings.Join(d.Enum, ", "))
		}
	case KindList:
		var parts []string
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				parts = append(parts, p)
			}
		}
		out = strings.Join(parts, ",")
	case KindLines:
		var parts []string
		for _, p := range strings.Split(v, "\n") {
			if p = strings.TrimSpace(p); p != "" { // TrimSpace also drops a \r
				parts = append(parts, p)
			}
		}
		out = strings.Join(parts, "\n")
	default:
		return "", fmt.Errorf("cannot be changed here")
	}
	if d.validate != nil {
		if err := d.validate(out); err != nil {
			return "", err
		}
	}
	return out, nil
}

// Registry holds the definitions, ABP's setting definition manager.
type Registry struct {
	byName map[string]Definition
	order  []string
}

// Lookup finds the definition of a flat key. A list item's key matches its
// pattern: domains.3.host is domains.<n>.host, at index 3.
func (r *Registry) Lookup(name string) (Definition, int, bool) {
	if d, ok := r.byName[name]; ok {
		return d, -1, true
	}
	segs := strings.Split(name, ".")
	for i, s := range segs {
		if n, err := strconv.Atoi(s); err == nil && n >= 0 && strconv.Itoa(n) == s {
			segs[i] = "<n>"
			if d, ok := r.byName[strings.Join(segs, ".")]; ok {
				return d, n, true
			}
			segs[i] = s
		}
	}
	return Definition{}, -1, false
}

// All lists the definitions in a stable order: by group, then by name.
func (r *Registry) All() []Definition {
	out := make([]Definition, 0, len(r.order))
	for _, n := range r.order {
		out = append(out, r.byName[n])
	}
	return out
}

// ItemName is a list item field's flat key.
func ItemName(list string, index int, field string) string {
	return list + "." + strconv.Itoa(index) + "." + field
}

// Fields lists the field names of a list's items, in definition order.
func (r *Registry) Fields(list string) []string {
	var out []string
	prefix := list + ".<n>."
	for _, n := range r.order {
		if strings.HasPrefix(n, prefix) {
			out = append(out, strings.TrimPrefix(n, prefix))
		}
	}
	return out
}

var (
	providersConfigOnly = []string{ProviderDefault, ProviderConfig}
	providersGlobal     = []string{ProviderDefault, ProviderConfig, ProviderGlobal}
	providersPersonal   = []string{ProviderDefault, ProviderGlobal, ProviderUser}
	providersDBListOnly = []string{ProviderDefault, ProviderGlobal}
)

// spec is what a definition adds to a configuration key: which providers may
// hold it beyond the deployment, its page, and when a change takes effect.
type spec struct {
	providers []string
	group     string
	apply     Apply
	enum      []string
	secret    bool
	encrypted bool
	managedBy string
	manage    identity.Permission
	validate  func(string) error
}

func minDuration(min time.Duration, what string) func(string) error {
	return func(v string) error {
		d, _ := time.ParseDuration(v)
		if d < min {
			return fmt.Errorf("%s cannot be less than %s", what, config.FormatDuration(min))
		}
		return nil
	}
}

func maxDuration(max time.Duration, what string) func(string) error {
	return func(v string) error {
		d, _ := time.ParseDuration(v)
		if d > max {
			return fmt.Errorf("%s cannot be more than %s", what, config.FormatDuration(max))
		}
		return nil
	}
}

func positiveDuration(what string) func(string) error {
	return func(v string) error {
		d, _ := time.ParseDuration(v)
		if d <= 0 {
			return fmt.Errorf("%s must be more than 0", what)
		}
		return nil
	}
}

// specs are the configuration keys an administrator may override at run
// time, and the list fields. Every other configuration key is the
// deployment's alone (DESIGN.qalum-settings.md §3).
var specs = map[string]spec{
	"console.pollInterval": {providers: providersGlobal, group: GroupConsole, apply: ApplyNextRequest, validate: minDuration(config.MinConsolePoll, "the update interval")},
	"console.accessTokenTTL": {providers: providersGlobal, group: GroupConsole, apply: ApplyNewToken, validate: func(v string) error {
		if err := positiveDuration("the access token lifetime")(v); err != nil {
			return err
		}
		return maxDuration(config.MaxConsoleAccessTTL, "the access token lifetime")(v)
	}},
	"console.sessionTTL":            {providers: providersGlobal, group: GroupConsole, apply: ApplyNewSession, validate: positiveDuration("the session lifetime")},
	"console.idleTimeout":           {providers: providersGlobal, group: GroupConsole, apply: ApplyNextRequest, validate: positiveDuration("the idle timeout")},
	"identity.registration":         {providers: providersGlobal, group: GroupIdentity, apply: ApplyNextSignIn, enum: []string{"approval", "auto", "disabled"}},
	"limits.maxRequestBody":         {providers: providersGlobal, group: GroupLimits, apply: ApplyNextRequest},
	"limits.maxResponseBody":        {providers: providersGlobal, group: GroupLimits, apply: ApplyNextRequest},
	"limits.responseHeaderTimeout":  {providers: providersGlobal, group: GroupLimits, apply: ApplyNextRequest, validate: positiveDuration("the response header timeout")},
	"limits.requestBodyIdleTimeout": {providers: providersGlobal, group: GroupLimits, apply: ApplyNextRequest, validate: positiveDuration("the request body idle timeout")},
	"limits.maxStreamsPerTunnel": {providers: providersGlobal, group: GroupLimits, apply: ApplyNewTunnel, validate: func(v string) error {
		if n, _ := strconv.Atoi(v); n < 1 {
			return fmt.Errorf("a tunnel needs at least 1 stream")
		}
		return nil
	}},
	"limits.maxTunnelsPerIdentity": {providers: providersGlobal, group: GroupLimits, apply: ApplyNewTunnel},
	"tunnels.gracePeriod":          {providers: providersGlobal, group: GroupTunnels, apply: ApplyImmediately, validate: positiveDuration("the grace period")},
	"tunnels.randomFallback":       {providers: providersGlobal, group: GroupTunnels, apply: ApplyImmediately},
	"audit.retention":              {providers: providersGlobal, group: GroupAudit, apply: ApplyNextRun},

	"domains.<n>.id":             {providers: providersGlobal, group: GroupTunnels, apply: ApplyImmediately},
	"domains.<n>.host":           {providers: providersGlobal, group: GroupTunnels, apply: ApplyImmediately},
	"domains.<n>.default":        {providers: providersGlobal, group: GroupTunnels, apply: ApplyImmediately},
	"domains.<n>.reservedLabels": {providers: providersGlobal, group: GroupTunnels, apply: ApplyImmediately},

	"identity.providers.<n>.id":            {providers: providersGlobal, group: GroupOIDC, apply: ApplyNextSignIn, managedBy: "oidc"},
	"identity.providers.<n>.issuer":        {providers: providersGlobal, group: GroupOIDC, apply: ApplyNextSignIn, managedBy: "oidc"},
	"identity.providers.<n>.clientID":      {providers: providersGlobal, group: GroupOIDC, apply: ApplyNextSignIn, managedBy: "oidc"},
	"identity.providers.<n>.clientSecret":  {providers: providersGlobal, group: GroupOIDC, apply: ApplyNextSignIn, managedBy: "oidc", secret: true, encrypted: true},
	"identity.providers.<n>.scopes":        {providers: providersGlobal, group: GroupOIDC, apply: ApplyNextSignIn, managedBy: "oidc"},
	"identity.providers.<n>.groupsClaim":   {providers: providersGlobal, group: GroupOIDC, apply: ApplyNextSignIn, managedBy: "oidc"},
	"identity.providers.<n>.allowedGroups": {providers: providersGlobal, group: GroupOIDC, apply: ApplyNextSignIn, managedBy: "oidc"},
	"identity.providers.<n>.adminGroups":   {providers: providersGlobal, group: GroupOIDC, apply: ApplyNextSignIn, managedBy: "oidc"},
	"identity.providers.<n>.registration":  {providers: providersGlobal, group: GroupOIDC, apply: ApplyNextSignIn, managedBy: "oidc", enum: []string{"", "approval", "auto", "disabled"}},
}

// configGroup places a deployment-only configuration key on a page.
func configGroup(key string) string {
	switch {
	case strings.HasPrefix(key, "console."):
		return GroupConsole
	case strings.HasPrefix(key, "identity.providers."):
		return GroupOIDC
	case strings.HasPrefix(key, "identity."):
		return GroupIdentity
	case strings.HasPrefix(key, "domains.") || strings.HasPrefix(key, "tunnels.") || key == "control.host":
		return GroupTunnels
	case strings.HasPrefix(key, "limits.") || strings.HasPrefix(key, "control."):
		return GroupLimits
	case strings.HasPrefix(key, "audit."):
		return GroupAudit
	default:
		return GroupDeployment
	}
}

// secretKeys are the deployment keys whose values never leave the server.
var secretKeys = map[string]bool{
	"seed.password": true,
	"database.url":  true,
	"cache.url":     true,
}

// NewRegistry builds the definitions: one per configuration key, the
// run-time ones specs names, and the settings that live in the database only.
func NewRegistry() *Registry {
	r := &Registry{byName: map[string]Definition{}}
	defaults := config.DefaultFlat()
	add := func(d Definition) {
		if v, ok := defaults[d.Name]; ok && !d.HasDefault {
			d.Default, d.HasDefault = v, true
		}
		r.byName[d.Name] = d
	}
	keys := append(config.Keys(), "identity.allowedClaims", "identity.providers.<n>.labels", "integrations")
	for _, key := range keys {
		d := Definition{Name: key, Kind: kindOfKey(key), Providers: providersConfigOnly,
			Group: configGroup(key), Apply: ApplyRestart, Secret: secretKeys[key]}
		if s, ok := specs[key]; ok {
			d.Providers, d.Group, d.Apply = s.providers, s.group, s.apply
			d.Secret, d.Encrypted, d.ManagedBy, d.validate = s.secret || d.Secret, s.encrypted, s.managedBy, s.validate
			if s.enum != nil {
				d.Kind, d.Enum = KindEnum, s.enum
			}
		}
		if strings.HasPrefix(key, ListDomains+".<n>.") {
			d.List = ListDomains
		} else if strings.HasPrefix(key, ListProviders+".<n>.") {
			d.List = ListProviders
		}
		d.ManagePermission = identity.PermSettingsWrite
		add(d)
	}
	// Deployment defaults that are pointers in the configuration and so have
	// no zero value to flatten.
	for name, def := range map[string]string{"console.enabled": "true", "identity.localAccounts": "true"} {
		d := r.byName[name]
		d.Default, d.HasDefault = def, true
		r.byName[name] = d
	}
	reg := r.byName["identity.registration"]
	reg.Default, reg.HasDefault = string(identity.DefaultRegistrationMode), true
	r.byName["identity.registration"] = reg

	// An OIDC provider stored through the console carries fields the
	// configuration file has no key for.
	for field, kind := range map[string]Kind{"displayName": KindString, "enabled": KindBool, "caPEM": KindString,
		"insecureSkipVerify": KindBool, "createdAt": KindString, "updatedAt": KindString} {
		d := Definition{Name: ListProviders + ".<n>." + field, Kind: kind, Providers: providersDBListOnly,
			Group: GroupOIDC, Apply: ApplyNextSignIn, List: ListProviders, ManagedBy: "oidc",
			ManagePermission: identity.PermSettingsWrite}
		switch field {
		case "enabled":
			d.Default, d.HasDefault = "true", true
		case "insecureSkipVerify":
			d.Default, d.HasDefault = "false", true
		}
		add(d)
	}

	// The settings that live in the database only.
	add(Definition{Name: RemoteAccess, Kind: KindEnum, Enum: []string{"allow", "deny"},
		Default: "deny", HasDefault: true, Providers: providersPersonal, Group: GroupRemote,
		Apply: ApplyImmediately, ManagePermission: identity.PermRemoteManage, ManagedBy: "remote"})
	add(Definition{Name: DeviceLoginConfirmation, Kind: KindBool, Default: "false", HasDefault: true,
		Providers: providersPersonal, Group: GroupSecurity, Apply: ApplyNextApproval,
		ManagePermission: identity.PermSettingsWrite, SelfPermission: identity.PermDeviceKeysSettings})

	// A list item's yes/no field is no unless the item says otherwise.
	for n, d := range r.byName {
		if d.List != "" && d.Kind == KindBool && !d.HasDefault {
			d.Default, d.HasDefault = "false", true
			r.byName[n] = d
		}
	}
	for n := range r.byName {
		r.order = append(r.order, n)
	}
	sort.Strings(r.order)
	return r
}

// The settings that live in the database only.
const (
	// RemoteAccess is RM-001's Remote eligibility: the global value is the
	// system default, an account's own value overrides it, and no account
	// value means the account follows the default.
	RemoteAccess = "remote.access"
	// DeviceLoginConfirmation is AUTH-026's confirmation code on approving a
	// device-key login.
	DeviceLoginConfirmation = "identity.deviceLoginConfirmation"
)

// kindOfKey reads a configuration key's type off the schema.
func kindOfKey(key string) Kind {
	switch key {
	case "identity.allowedClaims", "identity.providers.<n>.labels", "integrations":
		return KindMap
	}
	if k, ok := configKinds[key]; ok {
		return Kind(k)
	}
	return KindString
}

// configKinds is the configuration schema's type of every key.
var configKinds = config.KeyKinds()
