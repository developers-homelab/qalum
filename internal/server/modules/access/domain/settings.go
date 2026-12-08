package domain

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/server/foundation"
	"github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
)

// Setting providers in lookup priority order (most specific first).
const (
	SettingProviderUser    = "user"
	SettingProviderGlobal  = "global"
	SettingProviderConfig  = "config"
	SettingProviderDefault = "default"
)

// Setting value kinds (matching DESIGN.qalum-settings.md / CFG-009).
const (
	SettingKindString   = "string"
	SettingKindBool     = "bool"
	SettingKindInt      = "int"
	SettingKindDuration = "duration"
	SettingKindSize     = "size"
	SettingKindEnum     = "enum"
	SettingKindList     = "list"
	SettingKindLines    = "lines"
	SettingKindMap      = "map"
)

// Apply timing values reported to the console.
const (
	ApplyImmediately  = "immediately"
	ApplyNextRequest  = "next_request"
	ApplyNewToken     = "new_token"
	ApplyNewSession   = "new_session"
	ApplyNextSignIn   = "next_sign_in"
	ApplyNextApproval = "next_approval"
	ApplyNewTunnel    = "new_tunnel"
	ApplyNextRun      = "next_run"
	ApplyRestart      = "restart"
)

// Setting groups.
const (
	SettingGroupSecurity   = "security"
	SettingGroupConsole    = "console"
	SettingGroupIdentity   = "identity"
	SettingGroupOIDC       = "oidc"
	SettingGroupRemote     = "remote"
	SettingGroupTunnels    = "tunnels"
	SettingGroupLimits     = "limits"
	SettingGroupAudit      = "audit"
	SettingGroupDeployment = "deployment"
)

// List prefixes.
const (
	SettingListDomains   = "domains"
	SettingListProviders = "identity.providers"
)

// Database-only Qalum settings.
const (
	SettingRemoteAccess            = "remote.access"
	SettingDeviceLoginConfirmation = "identity.deviceLoginConfirmation"
)

// SettingDefinition describes one Qalum setting key or list item field pattern.
type SettingDefinition struct {
	Name             string
	Kind             string
	Default          string
	HasDefault       bool
	Enum             []string
	Providers        []string
	Encrypted        bool
	Secret           bool
	Group            string
	Apply            string
	List             string
	ManagePermission string
	SelfPermission   string
	ManagedBy        string
	Validate         func(string) error
}

// AllowsProvider reports whether provider may store a value for d.
func (d SettingDefinition) AllowsProvider(provider string) bool {
	for _, p := range d.Providers {
		if p == provider {
			return true
		}
	}
	return false
}

// Writable reports whether d accepts run-time writes at global or user scope.
func (d SettingDefinition) Writable() bool {
	return d.Kind != SettingKindMap && (d.AllowsProvider(SettingProviderGlobal) || d.AllowsProvider(SettingProviderUser))
}

// Normalize validates and canonicalizes a string value for d.
func (d SettingDefinition) Normalize(v string) (string, error) {
	v = strings.TrimSpace(v)
	var out string
	switch d.Kind {
	case SettingKindString:
		out = v
	case SettingKindBool:
		switch strings.ToLower(v) {
		case "true", "false":
			out = strings.ToLower(v)
		default:
			return "", fmt.Errorf("%w: %s must be true or false", contracts.ErrInvalid, d.Name)
		}
	case SettingKindInt:
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return "", fmt.Errorf("%w: %s must be a non-negative integer", contracts.ErrInvalid, d.Name)
		}
		out = strconv.Itoa(n)
	case SettingKindDuration:
		dur, err := time.ParseDuration(v)
		if err != nil || dur < 0 {
			return "", fmt.Errorf("%w: %s must be a valid non-negative duration", contracts.ErrInvalid, d.Name)
		}
		out = config.FormatDuration(dur)
	case SettingKindSize:
		b, err := config.ParseByteSize(v)
		if err != nil {
			return "", fmt.Errorf("%w: %s must be a valid byte size", contracts.ErrInvalid, d.Name)
		}
		out = b.String()
	case SettingKindEnum:
		for _, e := range d.Enum {
			if strings.EqualFold(v, e) {
				out = e
				break
			}
		}
		if out == "" {
			return "", fmt.Errorf("%w: %s must be one of %s", contracts.ErrInvalid, d.Name, strings.Join(d.Enum, ", "))
		}
	case SettingKindList:
		var parts []string
		for _, p := range strings.Split(v, ",") {
			if s := strings.TrimSpace(p); s != "" {
				parts = append(parts, s)
			}
		}
		out = strings.Join(parts, ",")
	case SettingKindLines:
		var parts []string
		for _, p := range strings.Split(v, "\n") {
			if s := strings.TrimSpace(p); s != "" {
				parts = append(parts, s)
			}
		}
		out = strings.Join(parts, "\n")
	default:
		return "", fmt.Errorf("%w: %s cannot be changed at run time", contracts.ErrSettingReadOnly, d.Name)
	}
	if d.Validate != nil {
		if err := d.Validate(out); err != nil {
			return "", fmt.Errorf("%w: %s: %v", contracts.ErrInvalid, d.Name, err)
		}
	}
	return out, nil
}

// SettingRegistry holds all shipped Qalum setting definitions.
type SettingRegistry struct {
	byName map[string]SettingDefinition
	order  []string
}

// Lookup finds the definition for flat key name, matching list item patterns
// such as "domains.0.host" -> ("domains.<n>.host", 0, true).
func (r *SettingRegistry) Lookup(name string) (SettingDefinition, int, bool) {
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
	return SettingDefinition{}, -1, false
}

// All returns all definitions in stable sorted order.
func (r *SettingRegistry) All() []SettingDefinition {
	out := make([]SettingDefinition, 0, len(r.order))
	for _, name := range r.order {
		out = append(out, r.byName[name])
	}
	return out
}

// ScalarWritableKeys returns all non-list setting names that can be persisted
// at global scope.
func (r *SettingRegistry) ScalarWritableKeys() []string {
	var out []string
	for _, name := range r.order {
		d := r.byName[name]
		if d.List == "" && d.AllowsProvider(SettingProviderGlobal) {
			out = append(out, name)
		}
	}
	return out
}

// ItemKey formats a list item flat key (e.g. "domains.0.host").
func ItemKey(list string, index int, field string) string {
	return list + "." + strconv.Itoa(index) + "." + field
}

var (
	providersConfigOnly = []string{SettingProviderConfig, SettingProviderDefault}
	providersGlobal     = []string{SettingProviderGlobal, SettingProviderConfig, SettingProviderDefault}
	providersPersonal   = []string{SettingProviderUser, SettingProviderGlobal, SettingProviderDefault}
	providersDBListOnly = []string{SettingProviderGlobal, SettingProviderDefault}
)

type settingSpec struct {
	providers []string
	group     string
	apply     string
	enum      []string
	secret    bool
	encrypted bool
	managedBy string
	validate  func(string) error
}

func minDurationCheck(min time.Duration, what string) func(string) error {
	return func(v string) error {
		d, _ := time.ParseDuration(v)
		if d < min {
			return fmt.Errorf("%s cannot be less than %s", what, config.FormatDuration(min))
		}
		return nil
	}
}

func maxDurationCheck(max time.Duration, what string) func(string) error {
	return func(v string) error {
		d, _ := time.ParseDuration(v)
		if d > max {
			return fmt.Errorf("%s cannot be more than %s", what, config.FormatDuration(max))
		}
		return nil
	}
}

func positiveDurationCheck(what string) func(string) error {
	return func(v string) error {
		d, _ := time.ParseDuration(v)
		if d <= 0 {
			return fmt.Errorf("%s must be more than 0", what)
		}
		return nil
	}
}

var qalumSettingSpecs = map[string]settingSpec{
	"console.pollInterval": {providers: providersGlobal, group: SettingGroupConsole, apply: ApplyNextRequest, validate: minDurationCheck(config.MinConsolePoll, "pollInterval")},
	"console.accessTokenTTL": {providers: providersGlobal, group: SettingGroupConsole, apply: ApplyNewToken, validate: func(v string) error {
		if err := positiveDurationCheck("accessTokenTTL")(v); err != nil {
			return err
		}
		return maxDurationCheck(config.MaxConsoleAccessTTL, "accessTokenTTL")(v)
	}},
	"console.sessionTTL":            {providers: providersGlobal, group: SettingGroupConsole, apply: ApplyNewSession, validate: positiveDurationCheck("sessionTTL")},
	"console.idleTimeout":           {providers: providersGlobal, group: SettingGroupConsole, apply: ApplyNextRequest, validate: positiveDurationCheck("idleTimeout")},
	"identity.registration":         {providers: providersGlobal, group: SettingGroupIdentity, apply: ApplyNextSignIn, enum: []string{"approval", "auto", "disabled"}},
	"limits.maxRequestBody":         {providers: providersGlobal, group: SettingGroupLimits, apply: ApplyNextRequest},
	"limits.maxResponseBody":        {providers: providersGlobal, group: SettingGroupLimits, apply: ApplyNextRequest},
	"limits.responseHeaderTimeout":  {providers: providersGlobal, group: SettingGroupLimits, apply: ApplyNextRequest, validate: positiveDurationCheck("responseHeaderTimeout")},
	"limits.requestBodyIdleTimeout": {providers: providersGlobal, group: SettingGroupLimits, apply: ApplyNextRequest, validate: positiveDurationCheck("requestBodyIdleTimeout")},
	"limits.maxStreamsPerTunnel": {providers: providersGlobal, group: SettingGroupLimits, apply: ApplyNewTunnel, validate: func(v string) error {
		if n, _ := strconv.Atoi(v); n < 1 {
			return fmt.Errorf("maxStreamsPerTunnel must be at least 1")
		}
		return nil
	}},
	"limits.maxTunnelsPerIdentity": {providers: providersGlobal, group: SettingGroupLimits, apply: ApplyNewTunnel},
	"tunnels.gracePeriod":          {providers: providersGlobal, group: SettingGroupTunnels, apply: ApplyImmediately, validate: positiveDurationCheck("gracePeriod")},
	"tunnels.randomFallback":       {providers: providersGlobal, group: SettingGroupTunnels, apply: ApplyImmediately},
	"audit.retention":              {providers: providersGlobal, group: SettingGroupAudit, apply: ApplyNextRun},

	"domains.<n>.id":             {providers: providersGlobal, group: SettingGroupTunnels, apply: ApplyImmediately},
	"domains.<n>.host":           {providers: providersGlobal, group: SettingGroupTunnels, apply: ApplyImmediately},
	"domains.<n>.default":        {providers: providersGlobal, group: SettingGroupTunnels, apply: ApplyImmediately},
	"domains.<n>.reservedLabels": {providers: providersGlobal, group: SettingGroupTunnels, apply: ApplyImmediately},

	"identity.providers.<n>.id":            {providers: providersGlobal, group: SettingGroupOIDC, apply: ApplyNextSignIn, managedBy: "oidc"},
	"identity.providers.<n>.issuer":        {providers: providersGlobal, group: SettingGroupOIDC, apply: ApplyNextSignIn, managedBy: "oidc"},
	"identity.providers.<n>.clientID":      {providers: providersGlobal, group: SettingGroupOIDC, apply: ApplyNextSignIn, managedBy: "oidc"},
	"identity.providers.<n>.clientSecret":  {providers: providersGlobal, group: SettingGroupOIDC, apply: ApplyNextSignIn, managedBy: "oidc", secret: true, encrypted: true},
	"identity.providers.<n>.scopes":        {providers: providersGlobal, group: SettingGroupOIDC, apply: ApplyNextSignIn, managedBy: "oidc"},
	"identity.providers.<n>.groupsClaim":   {providers: providersGlobal, group: SettingGroupOIDC, apply: ApplyNextSignIn, managedBy: "oidc"},
	"identity.providers.<n>.allowedGroups": {providers: providersGlobal, group: SettingGroupOIDC, apply: ApplyNextSignIn, managedBy: "oidc"},
	"identity.providers.<n>.adminGroups":   {providers: providersGlobal, group: SettingGroupOIDC, apply: ApplyNextSignIn, managedBy: "oidc"},
	"identity.providers.<n>.registration":  {providers: providersGlobal, group: SettingGroupOIDC, apply: ApplyNextSignIn, managedBy: "oidc", enum: []string{"", "approval", "auto", "disabled"}},
}

var secretSettingKeys = map[string]bool{
	"seed.password": true,
	"database.url":  true,
	"cache.url":     true,
}

var configKeyKinds = config.KeyKinds()

func settingGroupForKey(key string) string {
	switch {
	case strings.HasPrefix(key, "console."):
		return SettingGroupConsole
	case strings.HasPrefix(key, "identity.providers."):
		return SettingGroupOIDC
	case strings.HasPrefix(key, "identity."):
		return SettingGroupIdentity
	case strings.HasPrefix(key, "domains.") || strings.HasPrefix(key, "tunnels.") || key == "control.host":
		return SettingGroupTunnels
	case strings.HasPrefix(key, "limits.") || strings.HasPrefix(key, "control."):
		return SettingGroupLimits
	case strings.HasPrefix(key, "audit."):
		return SettingGroupAudit
	default:
		return SettingGroupDeployment
	}
}

func settingKindForKey(key string) string {
	switch key {
	case "identity.allowedClaims", "identity.providers.<n>.labels", "integrations":
		return SettingKindMap
	}
	if k, ok := configKeyKinds[key]; ok {
		return string(k)
	}
	return SettingKindString
}

// NewSettingRegistry constructs Qalum's full flat-key setting definition registry.
func NewSettingRegistry() *SettingRegistry {
	r := &SettingRegistry{byName: map[string]SettingDefinition{}}
	defaults := config.DefaultFlat()
	add := func(d SettingDefinition) {
		if v, ok := defaults[d.Name]; ok && !d.HasDefault {
			if !(d.Secret && v == "") {
				d.Default, d.HasDefault = v, true
			}
		}
		r.byName[d.Name] = d
	}

	keys := append(config.Keys(), "identity.allowedClaims", "identity.providers.<n>.labels", "integrations")
	for _, key := range keys {
		d := SettingDefinition{
			Name:             key,
			Kind:             settingKindForKey(key),
			Providers:        providersConfigOnly,
			Group:            settingGroupForKey(key),
			Apply:            ApplyRestart,
			Secret:           secretSettingKeys[key],
			ManagePermission: foundation.PermSettingsWrite,
		}
		if s, ok := qalumSettingSpecs[key]; ok {
			d.Providers = s.providers
			d.Group = s.group
			d.Apply = s.apply
			d.Secret = d.Secret || s.secret
			d.Encrypted = s.encrypted
			d.ManagedBy = s.managedBy
			d.Validate = s.validate
			if s.enum != nil {
				d.Kind = SettingKindEnum
				d.Enum = s.enum
			}
		}
		if strings.HasPrefix(key, SettingListDomains+".<n>.") {
			d.List = SettingListDomains
		} else if strings.HasPrefix(key, SettingListProviders+".<n>.") {
			d.List = SettingListProviders
		}
		add(d)
	}

	for name, def := range map[string]string{
		"console.enabled":        "true",
		"identity.localAccounts": "true",
		"identity.registration":  "approval",
	} {
		d := r.byName[name]
		d.Default, d.HasDefault = def, true
		r.byName[name] = d
	}

	for field, kind := range map[string]string{
		"displayName":        SettingKindString,
		"enabled":            SettingKindBool,
		"caPEM":              SettingKindString,
		"insecureSkipVerify": SettingKindBool,
		"createdAt":          SettingKindString,
		"updatedAt":          SettingKindString,
	} {
		d := SettingDefinition{
			Name:             SettingListProviders + ".<n>." + field,
			Kind:             kind,
			Providers:        providersDBListOnly,
			Group:            SettingGroupOIDC,
			Apply:            ApplyNextSignIn,
			List:             SettingListProviders,
			ManagedBy:        "oidc",
			ManagePermission: foundation.PermSettingsWrite,
		}
		switch field {
		case "enabled":
			d.Default, d.HasDefault = "true", true
		case "insecureSkipVerify":
			d.Default, d.HasDefault = "false", true
		}
		add(d)
	}

	add(SettingDefinition{
		Name:             SettingRemoteAccess,
		Kind:             SettingKindEnum,
		Enum:             []string{"allow", "deny"},
		Default:          "deny",
		HasDefault:       true,
		Providers:        providersPersonal,
		Group:            SettingGroupRemote,
		Apply:            ApplyImmediately,
		ManagePermission: foundation.PermRemoteManage,
		ManagedBy:        "remote",
	})
	add(SettingDefinition{
		Name:             SettingDeviceLoginConfirmation,
		Kind:             SettingKindBool,
		Default:          "false",
		HasDefault:       true,
		Providers:        providersPersonal,
		Group:            SettingGroupSecurity,
		Apply:            ApplyNextApproval,
		ManagePermission: foundation.PermSettingsWrite,
		SelfPermission:   foundation.PermDeviceKeysSettings,
	})

	for name, d := range r.byName {
		if d.List != "" && d.Kind == SettingKindBool && !d.HasDefault {
			d.Default, d.HasDefault = "false", true
			r.byName[name] = d
		}
	}
	for name := range r.byName {
		r.order = append(r.order, name)
	}
	sort.Strings(r.order)
	return r
}
