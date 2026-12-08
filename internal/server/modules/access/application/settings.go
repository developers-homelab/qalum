package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/platform/settings"
	"github.com/pangolin-framework/pangolin/security/scope"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/server/foundation"
	"github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	"github.com/developers-homelab/qalum/internal/server/modules/access/domain"
)

const (
	dynamicDomainsSettingKey = "qalum.domains"
	defaultSettingsCacheTTL  = 5 * time.Second
)

type cachedSettingValue struct {
	view      contracts.SettingValueView
	expiresAt time.Time
}

type storedDomainItem struct {
	Index          int      `json:"index"`
	ID             string   `json:"id"`
	Host           string   `json:"host"`
	Default        bool     `json:"default"`
	ReservedLabels []string `json:"reserved_labels"`
}

// SettingsService implements contracts.SettingsService over panGOlin's
// platform/settings/database.Store while preserving Qalum's CFG-006 flat-key
// namespace, config file/env/cli source provenance, secret masking, and
// locked config list items (domains.0.host -> 409 Conflict).
type SettingsService struct {
	stack  *foundation.Stack
	defs   *domain.SettingRegistry
	cfgVal map[string]string
	cfgSrc map[string]string

	cacheMu  sync.RWMutex
	cacheTTL time.Duration
	valCache map[string]cachedSettingValue
}

// NewSettingsService initializes Qalum's layered flat-key settings service.
func NewSettingsService(stack *foundation.Stack) *SettingsService {
	s := &SettingsService{
		stack:    stack,
		defs:     domain.NewSettingRegistry(),
		cfgVal:   map[string]string{},
		cfgSrc:   map[string]string{},
		cacheTTL: defaultSettingsCacheTTL,
		valCache: map[string]cachedSettingValue{},
	}
	if stack.Resolved != nil && stack.Resolved.Config != nil {
		flat := config.Flatten(stack.Resolved.Config)
		for _, k := range stack.Resolved.PresentKeys() {
			if v, ok := flat[k]; ok {
				s.cfgVal[k] = v
				src, _ := stack.Resolved.Present(k)
				s.cfgSrc[k] = string(src)
			}
		}
		if _, ok := s.cfgVal["identity.registration"]; !ok && stack.Resolved.Config.Identity.AutoProvision {
			s.cfgVal["identity.registration"] = "auto"
			s.cfgSrc["identity.registration"] = s.cfgSrc["identity.autoProvision"]
		}
	}
	return s
}

func (s *SettingsService) clockNow() time.Time {
	if s.stack != nil && s.stack.Clock != nil {
		return s.stack.Clock().UTC()
	}
	return time.Now().UTC()
}

func (s *SettingsService) invalidateCache() {
	s.cacheMu.Lock()
	clear(s.valCache)
	s.cacheMu.Unlock()
}

func (s *SettingsService) getCached(key string) (contracts.SettingValueView, bool) {
	if s.cacheTTL <= 0 {
		return contracts.SettingValueView{}, false
	}
	now := s.clockNow()
	s.cacheMu.RLock()
	entry, ok := s.valCache[key]
	s.cacheMu.RUnlock()
	if !ok || !now.Before(entry.expiresAt) {
		return contracts.SettingValueView{}, false
	}
	return entry.view, true
}

func (s *SettingsService) putCached(key string, v contracts.SettingValueView) {
	if s.cacheTTL <= 0 {
		return
	}
	s.cacheMu.Lock()
	s.valCache[key] = cachedSettingValue{
		view:      v,
		expiresAt: s.clockNow().Add(s.cacheTTL),
	}
	s.cacheMu.Unlock()
}

func (s *SettingsService) recordSettingAuditInUOW(work context.Context, actorID, targetID string, detail map[string]any) error {
	if s.stack == nil || s.stack.Audit == nil {
		return nil
	}
	resource := "qalum"
	if targetID != "" {
		resource = "principal:" + targetID
	}
	rec := audit.Record{
		Action:   "setting_changed",
		Resource: resource,
		Result:   "ok",
		Trace:    "qalum",
	}
	if targetID != "" {
		rec.Extra.Set("subject_id", targetID)
	}
	if actorID != "" {
		rec.Extra.Set("actor_id", actorID)
	}
	for k, v := range detail {
		if k == "" || v == nil {
			continue
		}
		rec.Extra.Set(k, v)
	}
	_, err := s.stack.Audit.Record(work, rec)
	return err
}

func globalLayer() settings.Layer {
	return settings.Layer{}
}

func userLayer(principalID string) settings.Layer {
	return settings.Layer{
		Ref:  foundation.HostScopeRef,
		User: scope.PrincipalRef{Kind: "user", ID: principalID},
	}
}

func (s *SettingsService) readStoredString(ctx context.Context, layer settings.Layer, key string) (string, bool, error) {
	ds, err := s.stack.SettingsStore.ReadDetailed(ctx, []settings.Layer{layer}, key)
	if err != nil {
		return "", false, err
	}
	raw, ok := ds.ByLayer[layer]
	if !ok {
		return "", false, nil
	}
	var val string
	if err := json.Unmarshal(raw, &val); err != nil {
		return "", false, err
	}
	return val, true, nil
}

func (s *SettingsService) writeStoredString(ctx context.Context, layer settings.Layer, key, value string) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = s.stack.SettingsStore.Put(ctx, layer, key, raw)
	return err
}

func (s *SettingsService) deleteStoredKey(ctx context.Context, layer settings.Layer, key string) error {
	_, err := s.stack.SettingsStore.Delete(ctx, layer, key)
	return err
}

func (s *SettingsService) readDynamicDomains(ctx context.Context) ([]storedDomainItem, error) {
	ds, err := s.stack.SettingsStore.ReadDetailed(ctx, []settings.Layer{globalLayer()}, dynamicDomainsSettingKey)
	if err != nil {
		return nil, err
	}
	raw, ok := ds.ByLayer[globalLayer()]
	if !ok || len(raw) == 0 {
		return nil, nil
	}
	var items []storedDomainItem
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}
	return items, nil
}

func (s *SettingsService) writeDynamicDomains(ctx context.Context, items []storedDomainItem) error {
	raw, err := json.Marshal(items)
	if err != nil {
		return err
	}
	_, err = s.stack.SettingsStore.Put(ctx, globalLayer(), dynamicDomainsSettingKey, raw)
	return err
}

func (s *SettingsService) configHasItem(list string, index int) bool {
	if list == domain.SettingListDomains && s.stack != nil && s.stack.Config != nil && index >= 0 && index < len(s.stack.Config.Domains) {
		return true
	}
	prefix := list + "." + strconv.Itoa(index) + "."
	for k := range s.cfgVal {
		if strings.HasPrefix(k, prefix) {
			return true
		}
	}
	return false
}

func (s *SettingsService) resolveValue(ctx context.Context, name string, def domain.SettingDefinition, index int, targetPrincipalID string) (contracts.SettingValueView, error) {
	locked := def.List != "" && index >= 0 && s.configHasItem(def.List, index)
	view := contracts.SettingValueView{
		Name:             name,
		Kind:             def.Kind,
		Group:            def.Group,
		Apply:            def.Apply,
		Secret:           def.Secret,
		Writable:         def.Writable() && !locked,
		Locked:           locked,
		ManagedBy:        def.ManagedBy,
		Enum:             def.Enum,
		Providers:        def.Providers,
		ManagePermission: def.ManagePermission,
		SelfPermission:   def.SelfPermission,
	}

	var dynDomains []storedDomainItem
	if def.List == domain.SettingListDomains && index >= 0 {
		var err error
		dynDomains, err = s.readDynamicDomains(ctx)
		if err != nil {
			return contracts.SettingValueView{}, err
		}
	}

	lookupGlobal := func() (string, bool, error) {
		if def.List == domain.SettingListDomains && index >= 0 {
			dynPos := index - len(s.stack.Config.Domains)
			if dynPos >= 0 && dynPos < len(dynDomains) {
				it := dynDomains[dynPos]
				field := strings.TrimPrefix(name, domain.SettingListDomains+"."+strconv.Itoa(index)+".")
				switch field {
				case "id":
					return it.ID, it.ID != "", nil
				case "host":
					return it.Host, it.Host != "", nil
				case "default":
					return strconv.FormatBool(it.Default), true, nil
				case "reservedLabels":
					return strings.Join(it.ReservedLabels, ","), len(it.ReservedLabels) > 0, nil
				}
			}
			return "", false, nil
		}
		return s.readStoredString(ctx, globalLayer(), name)
	}

	order := []string{
		domain.SettingProviderUser,
		domain.SettingProviderGlobal,
		domain.SettingProviderConfig,
		domain.SettingProviderDefault,
	}
	for _, prov := range order {
		if !def.AllowsProvider(prov) {
			continue
		}
		layer := contracts.SettingLayerView{Provider: prov}
		switch prov {
		case domain.SettingProviderUser:
			if targetPrincipalID != "" {
				layer.Key = targetPrincipalID
				val, ok, err := s.readStoredString(ctx, userLayer(targetPrincipalID), name)
				if err != nil {
					return contracts.SettingValueView{}, err
				}
				if ok && !(def.Secret && val == "") {
					layer.Value, layer.Has = val, true
				}
			}
		case domain.SettingProviderGlobal:
			if !locked {
				val, ok, err := lookupGlobal()
				if err != nil {
					return contracts.SettingValueView{}, err
				}
				if ok && !(def.Secret && val == "") {
					layer.Value, layer.Has = val, true
				}
			}
		case domain.SettingProviderConfig:
			if v, ok := s.cfgVal[name]; ok && !(def.Secret && v == "") {
				layer.Value, layer.Has, layer.Source = v, true, s.cfgSrc[name]
			}
		case domain.SettingProviderDefault:
			if def.HasDefault && !(def.Secret && def.Default == "") {
				layer.Value, layer.Has = def.Default, true
			}
		}
		if def.Secret && layer.Has {
			layer.Value = ""
		}
		view.Chain = append(view.Chain, layer)
		if !view.HasValue && layer.Has {
			view.HasValue = true
			view.Provider = prov
			if !def.Secret {
				view.Value = layer.Value
			}
		}
	}
	return view, nil
}

// List returns all effective settings (scalar + config/dynamic domain list items).
func (s *SettingsService) List(ctx context.Context, actorID, targetPrincipalID string) ([]contracts.SettingValueView, error) {
	actorCtx, err := s.stack.BindUser(ctx, actorID)
	if err != nil {
		return nil, contracts.ErrUnauthorized
	}
	var out []contracts.SettingValueView
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		for _, def := range s.defs.All() {
			if def.List != "" {
				continue
			}
			v, err := s.resolveValue(work, def.Name, def, -1, targetPrincipalID)
			if err != nil {
				return err
			}
			out = append(out, v)
		}
		domains, err := s.listDomainsInUOW(work)
		if err != nil {
			return err
		}
		for _, dom := range domains {
			for _, field := range []string{"id", "host", "default", "reservedLabels"} {
				k := domain.ItemKey(domain.SettingListDomains, dom.Index, field)
				def, idx, ok := s.defs.Lookup(k)
				if !ok {
					continue
				}
				v, err := s.resolveValue(work, k, def, idx, targetPrincipalID)
				if err != nil {
					return err
				}
				out = append(out, v)
			}
		}
		return nil
	})
	return out, err
}

// Get resolves one flat setting key. When called inside an already-active UOW
// (e.g. from TTLResolver or dualOIDCStore during a user-bound transaction), it
// reads directly within that transaction instead of rebinding a system UOW.
func (s *SettingsService) Get(ctx context.Context, name, targetPrincipalID string) (contracts.SettingValueView, error) {
	trimmed := strings.TrimSpace(name)
	def, idx, ok := s.defs.Lookup(trimmed)
	if !ok {
		return contracts.SettingValueView{}, contracts.ErrSettingUnknown
	}
	if _, inUOW := s.stack.UOW.Current(ctx); inUOW {
		return s.resolveValue(ctx, trimmed, def, idx, targetPrincipalID)
	}
	cacheKey := trimmed + "\x00" + targetPrincipalID
	if cached, ok := s.getCached(cacheKey); ok {
		return cached, nil
	}
	sysCtx, err := s.stack.BindSystem(ctx)
	if err != nil {
		return contracts.SettingValueView{}, err
	}
	var out contracts.SettingValueView
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		var e error
		out, e = s.resolveValue(work, trimmed, def, idx, targetPrincipalID)
		return e
	})
	if err == nil {
		s.putCached(cacheKey, out)
	}
	return out, err
}

func (s *SettingsService) checkSessionTokenOrderInUOW(work context.Context) error {
	accDef, _, ok1 := s.defs.Lookup("console.accessTokenTTL")
	sesDef, _, ok2 := s.defs.Lookup("console.sessionTTL")
	if !ok1 || !ok2 {
		return nil
	}
	accView, err := s.resolveValue(work, "console.accessTokenTTL", accDef, -1, "")
	if err != nil {
		return err
	}
	sesView, err := s.resolveValue(work, "console.sessionTTL", sesDef, -1, "")
	if err != nil {
		return err
	}
	accTTL, err1 := time.ParseDuration(accView.Value)
	sesTTL, err2 := time.ParseDuration(sesView.Value)
	if err1 == nil && err2 == nil && sesTTL > 0 && accTTL > sesTTL {
		return fmt.Errorf("%w: console.accessTokenTTL (%s) exceeds console.sessionTTL (%s)",
			contracts.ErrInvalid, config.FormatDuration(accTTL), config.FormatDuration(sesTTL))
	}
	return nil
}

func (s *SettingsService) authorizeSettingWrite(ctx context.Context, actorID, scopeKind, targetPrincipalID string, def domain.SettingDefinition, index int) (context.Context, error) {
	actorCtx, err := s.stack.BindUser(ctx, actorID)
	if err != nil {
		return nil, contracts.ErrUnauthorized
	}
	if def.ManagedBy != "" {
		return nil, contracts.ErrSettingManagedByFeature
	}
	if def.List != "" && index >= 0 && s.configHasItem(def.List, index) {
		return nil, contracts.ErrSettingLocked
	}
	if !def.Writable() {
		return nil, contracts.ErrSettingReadOnly
	}
	if !def.AllowsProvider(scopeKind) {
		return nil, contracts.ErrSettingReadOnly
	}
	if scopeKind == domain.SettingProviderUser && targetPrincipalID == actorID && def.SelfPermission != "" {
		if err := s.stack.Authorizer.Authorize(actorCtx, def.SelfPermission); err != nil {
			if errors.Is(err, scope.ErrDenied) {
				return nil, contracts.ErrForbidden
			}
			return nil, err
		}
		return actorCtx, nil
	}
	perm := def.ManagePermission
	if perm == "" {
		perm = foundation.PermSettingsWrite
	}
	if err := s.stack.Authorizer.Authorize(actorCtx, perm); err != nil {
		if errors.Is(err, scope.ErrDenied) {
			return nil, contracts.ErrForbidden
		}
		return nil, err
	}
	return actorCtx, nil
}

// Set validates, normalizes, and persists one runtime setting override.
func (s *SettingsService) Set(ctx context.Context, actorID, scopeKind, targetPrincipalID, name, value string) (contracts.SettingValueView, error) {
	name = strings.TrimSpace(name)
	scopeKind = strings.ToLower(strings.TrimSpace(scopeKind))
	if scopeKind == "" {
		scopeKind = domain.SettingProviderGlobal
	}
	def, idx, ok := s.defs.Lookup(name)
	if !ok {
		return contracts.SettingValueView{}, contracts.ErrSettingUnknown
	}
	actorCtx, err := s.authorizeSettingWrite(ctx, actorID, scopeKind, targetPrincipalID, def, idx)
	if err != nil {
		return contracts.SettingValueView{}, err
	}
	norm, err := def.Normalize(value)
	if err != nil {
		return contracts.SettingValueView{}, err
	}
	var out contracts.SettingValueView
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		if scopeKind == domain.SettingProviderUser {
			if strings.TrimSpace(targetPrincipalID) == "" {
				return fmt.Errorf("%w: target principal id is required for user scope", contracts.ErrInvalid)
			}
			if err := s.writeStoredString(work, userLayer(targetPrincipalID), name, norm); err != nil {
				return err
			}
		} else {
			if err := s.writeStoredString(work, globalLayer(), name, norm); err != nil {
				return err
			}
		}
		if name == "console.accessTokenTTL" || name == "console.sessionTTL" {
			if err := s.checkSessionTokenOrderInUOW(work); err != nil {
				return err
			}
		}
		if err := s.recordSettingAuditInUOW(work, actorID, targetPrincipalID, map[string]any{
			"scope": scopeKind,
			"name":  name,
		}); err != nil {
			return err
		}
		out, err = s.resolveValue(work, name, def, idx, targetPrincipalID)
		return err
	})
	if err != nil {
		return contracts.SettingValueView{}, err
	}
	s.invalidateCache()
	foundation.Publish(s.stack.Events, ctx, contracts.SettingsChangedEvent{
		Key:      name,
		Scope:    scopeKind,
		TargetID: targetPrincipalID,
	})
	return out, nil
}

// Reset removes a runtime setting override so lookup falls back to lower layers.
func (s *SettingsService) Reset(ctx context.Context, actorID, scopeKind, targetPrincipalID, name string) (contracts.SettingValueView, error) {
	name = strings.TrimSpace(name)
	scopeKind = strings.ToLower(strings.TrimSpace(scopeKind))
	if scopeKind == "" {
		scopeKind = domain.SettingProviderGlobal
	}
	def, idx, ok := s.defs.Lookup(name)
	if !ok {
		return contracts.SettingValueView{}, contracts.ErrSettingUnknown
	}
	actorCtx, err := s.authorizeSettingWrite(ctx, actorID, scopeKind, targetPrincipalID, def, idx)
	if err != nil {
		return contracts.SettingValueView{}, err
	}
	var out contracts.SettingValueView
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		layer := globalLayer()
		if scopeKind == domain.SettingProviderUser {
			layer = userLayer(targetPrincipalID)
		}
		if err := s.deleteStoredKey(work, layer, name); err != nil {
			return err
		}
		if name == "console.accessTokenTTL" || name == "console.sessionTTL" {
			if err := s.checkSessionTokenOrderInUOW(work); err != nil {
				return err
			}
		}
		if err := s.recordSettingAuditInUOW(work, actorID, targetPrincipalID, map[string]any{
			"scope":   scopeKind,
			"name":    name,
			"cleared": true,
		}); err != nil {
			return err
		}
		out, err = s.resolveValue(work, name, def, idx, targetPrincipalID)
		return err
	})
	if err != nil {
		return contracts.SettingValueView{}, err
	}
	s.invalidateCache()
	foundation.Publish(s.stack.Events, ctx, contracts.SettingsChangedEvent{
		Key:      name,
		Scope:    scopeKind,
		TargetID: targetPrincipalID,
	})
	return out, nil
}

// ApplyBatch atomically validates and applies scalar setting writes/resets and
// dynamic domain mutations inside a single ReadWrite UOW transaction.
func (s *SettingsService) ApplyBatch(ctx context.Context, actorID, scopeKind, targetPrincipalID string, req contracts.SettingsBatchRequest) error {
	scopeKind = strings.ToLower(strings.TrimSpace(scopeKind))
	if scopeKind == "" {
		scopeKind = domain.SettingProviderGlobal
	}
	actorCtx, err := s.stack.BindUser(ctx, actorID)
	if err != nil {
		return contracts.ErrUnauthorized
	}
	if scopeKind == domain.SettingProviderUser && strings.TrimSpace(targetPrincipalID) == "" {
		return &contracts.SettingWriteError{
			Setting: "scope",
			Err:     fmt.Errorf("%w: target principal id is required for user scope", contracts.ErrInvalid),
		}
	}

	type validatedScalar struct {
		name  string
		value *string
	}
	scalars := make([]validatedScalar, 0, len(req.Scalars))
	for _, sc := range req.Scalars {
		name := strings.TrimSpace(sc.Name)
		def, idx, ok := s.defs.Lookup(name)
		if !ok {
			return &contracts.SettingWriteError{Setting: name, Err: contracts.ErrSettingUnknown}
		}
		if _, err := s.authorizeSettingWrite(ctx, actorID, scopeKind, targetPrincipalID, def, idx); err != nil {
			return &contracts.SettingWriteError{Setting: name, Err: err}
		}
		if sc.Value != nil {
			norm, err := def.Normalize(*sc.Value)
			if err != nil {
				return &contracts.SettingWriteError{Setting: name, Err: err}
			}
			scalars = append(scalars, validatedScalar{name: name, value: &norm})
		} else {
			scalars = append(scalars, validatedScalar{name: name, value: nil})
		}
	}

	if len(req.Domains) > 0 {
		if scopeKind != domain.SettingProviderGlobal {
			return &contracts.SettingWriteError{Setting: "domains", Err: contracts.ErrForbidden}
		}
		if err := s.stack.Authorizer.Authorize(actorCtx, foundation.PermSettingsWrite); err != nil {
			if errors.Is(err, scope.ErrDenied) {
				return &contracts.SettingWriteError{Setting: "domains", Err: contracts.ErrForbidden}
			}
			return err
		}
	}

	domainOps := append([]contracts.SettingBatchDomain(nil), req.Domains...)
	sort.Slice(domainOps, func(i, j int) bool { return domainOps[i].Index < domainOps[j].Index })

	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		if len(domainOps) > 0 {
			dyn, err := s.readDynamicDomains(work)
			if err != nil {
				return err
			}
			base := len(s.stack.Config.Domains)
			working := make([]storedDomainItem, len(dyn))
			copy(working, dyn)
			for i := range working {
				working[i].Index = base + i
			}
			deleted := make([]bool, len(working))
			var added []storedDomainItem
			var explicitTrueDefaults []int
			type domAudit struct {
				name    string
				action  string
				cleared bool
			}
			var domAudits []domAudit

			for _, op := range domainOps {
				opKey := fmt.Sprintf("domains.%d", op.Index)
				if op.Index < base {
					return &contracts.SettingWriteError{Setting: opKey, Err: contracts.ErrSettingLocked}
				}
				pos := op.Index - base
				if op.Delete {
					if pos >= 0 && pos < len(working) && !deleted[pos] {
						deleted[pos] = true
						domAudits = append(domAudits, domAudit{name: opKey, action: "deleted", cleared: true})
					}
					continue
				}
				if pos >= 0 && pos < len(working) && !deleted[pos] {
					if op.ID != nil {
						working[pos].ID = strings.TrimSpace(*op.ID)
					}
					if op.Host != nil {
						working[pos].Host = strings.ToLower(strings.TrimSpace(*op.Host))
					}
					if op.Default != nil {
						working[pos].Default = *op.Default
						if *op.Default {
							explicitTrueDefaults = append(explicitTrueDefaults, op.Index)
						}
					}
					if op.ReservedLabels != nil {
						working[pos].ReservedLabels = domain.CleanStringList(*op.ReservedLabels)
					}
					if working[pos].ID == "" {
						working[pos].ID = working[pos].Host
					}
					domAudits = append(domAudits, domAudit{name: opKey, action: "updated"})
				} else {
					var host, id string
					var isDef bool
					var reserved []string
					if op.Host != nil {
						host = strings.ToLower(strings.TrimSpace(*op.Host))
					}
					if op.ID != nil {
						id = strings.TrimSpace(*op.ID)
					}
					if id == "" {
						id = host
					}
					if op.Default != nil {
						isDef = *op.Default
						if isDef {
							explicitTrueDefaults = append(explicitTrueDefaults, op.Index)
						}
					}
					if op.ReservedLabels != nil {
						reserved = domain.CleanStringList(*op.ReservedLabels)
					}
					added = append(added, storedDomainItem{
						Index:          op.Index,
						ID:             id,
						Host:           host,
						Default:        isDef,
						ReservedLabels: reserved,
					})
					domAudits = append(domAudits, domAudit{name: opKey, action: "added"})
				}
			}

			nextDyn := make([]storedDomainItem, 0, len(working)+len(added))
			for i, it := range working {
				if deleted[i] {
					continue
				}
				nextDyn = append(nextDyn, it)
			}
			nextDyn = append(nextDyn, added...)

			if len(explicitTrueDefaults) > 1 {
				return &contracts.SettingWriteError{
					Setting: "domains",
					Err:     fmt.Errorf("%w: at most one domain can be the default", contracts.ErrInvalid),
				}
			}
			if len(explicitTrueDefaults) == 1 {
				winner := explicitTrueDefaults[0]
				for i := range nextDyn {
					if nextDyn[i].Index != winner {
						nextDyn[i].Default = false
					}
				}
			}
			for i := range nextDyn {
				nextDyn[i].Index = base + i
			}
			if badKey, verr := s.validateDomains(nextDyn); verr != nil {
				return &contracts.SettingWriteError{Setting: badKey, Err: verr}
			}
			if err := s.writeDynamicDomains(work, nextDyn); err != nil {
				return err
			}
			for _, da := range domAudits {
				detail := map[string]any{
					"scope":  domain.SettingProviderGlobal,
					"name":   da.name,
					"action": da.action,
				}
				if da.cleared {
					detail["cleared"] = true
				}
				if err := s.recordSettingAuditInUOW(work, actorID, "", detail); err != nil {
					return err
				}
			}
		}

		layer := globalLayer()
		if scopeKind == domain.SettingProviderUser {
			layer = userLayer(targetPrincipalID)
		}
		var touchedAccessTTL, touchedSessionTTL bool
		for _, sc := range scalars {
			if sc.value == nil {
				if err := s.deleteStoredKey(work, layer, sc.name); err != nil {
					return &contracts.SettingWriteError{Setting: sc.name, Err: err}
				}
			} else {
				if err := s.writeStoredString(work, layer, sc.name, *sc.value); err != nil {
					return &contracts.SettingWriteError{Setting: sc.name, Err: err}
				}
			}
			if sc.name == "console.accessTokenTTL" {
				touchedAccessTTL = true
			}
			if sc.name == "console.sessionTTL" {
				touchedSessionTTL = true
			}
			detail := map[string]any{"scope": scopeKind, "name": sc.name}
			if sc.value == nil {
				detail["cleared"] = true
			}
			if err := s.recordSettingAuditInUOW(work, actorID, targetPrincipalID, detail); err != nil {
				return err
			}
		}
		if touchedAccessTTL || touchedSessionTTL {
			if err := s.checkSessionTokenOrderInUOW(work); err != nil {
				bad := "console.accessTokenTTL"
				if !touchedAccessTTL {
					bad = "console.sessionTTL"
				}
				return &contracts.SettingWriteError{Setting: bad, Err: err}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.invalidateCache()
	if len(domainOps) > 0 {
		foundation.Publish(s.stack.Events, ctx, contracts.SettingsChangedEvent{Key: "domains", Scope: "global"})
	}
	for _, sc := range scalars {
		foundation.Publish(s.stack.Events, ctx, contracts.SettingsChangedEvent{
			Key:      sc.name,
			Scope:    scopeKind,
			TargetID: targetPrincipalID,
		})
	}
	return nil
}

func (s *SettingsService) validateDomains(dyn []storedDomainItem) (string, error) {
	all := make([]config.DomainConfig, 0, len(s.stack.Config.Domains)+len(dyn))
	seenID := make(map[string]bool, len(s.stack.Config.Domains)+len(dyn))
	configHasDefault := false
	defaultCount := 0

	for _, d := range s.stack.Config.Domains {
		all = append(all, d)
		if id := strings.TrimSpace(d.ID); id != "" {
			seenID[strings.ToLower(id)] = true
		}
		if d.Default {
			configHasDefault = true
			defaultCount++
		}
	}
	base := len(s.stack.Config.Domains)
	for i, it := range dyn {
		idx := base + i
		host := strings.ToLower(strings.TrimSpace(it.Host))
		if host == "" {
			return domain.ItemKey(domain.SettingListDomains, idx, "host"), fmt.Errorf("%w: domain host is required", contracts.ErrInvalid)
		}
		if strings.ContainsAny(host, " \t\r\n/\\?#") || strings.Contains(host, "://") {
			return domain.ItemKey(domain.SettingListDomains, idx, "host"), fmt.Errorf("%w: invalid domain host %q", contracts.ErrInvalid, host)
		}
		id := strings.TrimSpace(it.ID)
		if id == "" {
			id = host
		}
		if seenID[strings.ToLower(id)] {
			return domain.ItemKey(domain.SettingListDomains, idx, "id"), fmt.Errorf("%w: duplicate domain id %q", contracts.ErrConflict, id)
		}
		seenID[strings.ToLower(id)] = true
		if it.Default {
			if configHasDefault {
				return domain.ItemKey(domain.SettingListDomains, idx, "default"), fmt.Errorf("%w: a configuration domain is already marked as default", contracts.ErrInvalid)
			}
			defaultCount++
			if defaultCount > 1 {
				return domain.ItemKey(domain.SettingListDomains, idx, "default"), fmt.Errorf("%w: at most one domain can be the default", contracts.ErrInvalid)
			}
		}
		all = append(all, config.DomainConfig{
			ID:             id,
			Host:           host,
			Default:        it.Default,
			ReservedLabels: it.ReservedLabels,
		})
	}
	if errs := config.CheckDomains(all, s.stack.Config.Control.Host); len(errs) > 0 {
		msg := strings.Join(errs, "; ")
		if strings.Contains(msg, "overlap") {
			return "domains", fmt.Errorf("%w: %s", contracts.ErrConflict, msg)
		}
		return "domains", fmt.Errorf("%w: %s", contracts.ErrInvalid, msg)
	}
	return "", nil
}

func (s *SettingsService) listDomainsInUOW(work context.Context) ([]contracts.SettingDomain, error) {
	var out []contracts.SettingDomain
	for i, d := range s.stack.Config.Domains {
		out = append(out, contracts.SettingDomain{
			Index:          i,
			ID:             d.ID,
			Host:           d.Host,
			Default:        d.Default,
			ReservedLabels: append([]string(nil), d.ReservedLabels...),
			Source:         domain.SettingProviderConfig,
			Locked:         true,
		})
	}
	dyn, err := s.readDynamicDomains(work)
	if err != nil {
		return nil, err
	}
	base := len(s.stack.Config.Domains)
	for i, it := range dyn {
		out = append(out, contracts.SettingDomain{
			Index:          base + i,
			ID:             it.ID,
			Host:           it.Host,
			Default:        it.Default,
			ReservedLabels: append([]string(nil), it.ReservedLabels...),
			Source:         domain.SettingProviderGlobal,
			Locked:         false,
		})
	}
	return out, nil
}

// ListDomains returns merged config (locked) + dynamic (editable) tunnel domains.
func (s *SettingsService) ListDomains(ctx context.Context) ([]contracts.SettingDomain, error) {
	sysCtx, err := s.stack.BindSystem(ctx)
	if err != nil {
		return nil, err
	}
	var out []contracts.SettingDomain
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		var e error
		out, e = s.listDomainsInUOW(work)
		return e
	})
	return out, err
}

// AddDomain appends a dynamic tunnel domain (requires settings:write).
func (s *SettingsService) AddDomain(ctx context.Context, actorID, id, host string, isDefault bool, reservedLabels []string) (contracts.SettingDomain, error) {
	actorCtx, err := s.stack.BindUser(ctx, actorID)
	if err != nil {
		return contracts.SettingDomain{}, contracts.ErrUnauthorized
	}
	if err := s.stack.Authorizer.Authorize(actorCtx, foundation.PermSettingsWrite); err != nil {
		return contracts.SettingDomain{}, contracts.ErrForbidden
	}
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return contracts.SettingDomain{}, fmt.Errorf("%w: domain host is required", contracts.ErrInvalid)
	}
	id = strings.TrimSpace(id)
	if id == "" {
		id = host
	}
	var created contracts.SettingDomain
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		dyn, err := s.readDynamicDomains(work)
		if err != nil {
			return err
		}
		if isDefault {
			for i := range dyn {
				dyn[i].Default = false
			}
		}
		base := len(s.stack.Config.Domains)
		item := storedDomainItem{
			Index:          base + len(dyn),
			ID:             id,
			Host:           host,
			Default:        isDefault,
			ReservedLabels: domain.CleanStringList(reservedLabels),
		}
		dyn = append(dyn, item)
		for i := range dyn {
			dyn[i].Index = base + i
		}
		if _, verr := s.validateDomains(dyn); verr != nil {
			return verr
		}
		if err := s.writeDynamicDomains(work, dyn); err != nil {
			return err
		}
		if err := s.recordSettingAuditInUOW(work, actorID, "", map[string]any{
			"scope":  domain.SettingProviderGlobal,
			"name":   fmt.Sprintf("domains.%d", item.Index),
			"action": "added",
		}); err != nil {
			return err
		}
		created = contracts.SettingDomain{
			Index:          item.Index,
			ID:             item.ID,
			Host:           item.Host,
			Default:        item.Default,
			ReservedLabels: item.ReservedLabels,
			Source:         domain.SettingProviderGlobal,
			Locked:         false,
		}
		return nil
	})
	if err == nil {
		s.invalidateCache()
		foundation.Publish(s.stack.Events, ctx, contracts.SettingsChangedEvent{Key: "domains", Scope: "global"})
	}
	return created, err
}

// UpdateDomain modifies a dynamic tunnel domain; config domains return ErrSettingLocked.
func (s *SettingsService) UpdateDomain(ctx context.Context, actorID string, index int, id, host string, isDefault bool, reservedLabels []string) (contracts.SettingDomain, error) {
	actorCtx, err := s.stack.BindUser(ctx, actorID)
	if err != nil {
		return contracts.SettingDomain{}, contracts.ErrUnauthorized
	}
	if err := s.stack.Authorizer.Authorize(actorCtx, foundation.PermSettingsWrite); err != nil {
		return contracts.SettingDomain{}, contracts.ErrForbidden
	}
	base := len(s.stack.Config.Domains)
	if index < base {
		return contracts.SettingDomain{}, contracts.ErrSettingLocked
	}
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return contracts.SettingDomain{}, fmt.Errorf("%w: domain host is required", contracts.ErrInvalid)
	}
	id = strings.TrimSpace(id)
	if id == "" {
		id = host
	}
	var updated contracts.SettingDomain
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		dyn, err := s.readDynamicDomains(work)
		if err != nil {
			return err
		}
		pos := index - base
		if pos < 0 || pos >= len(dyn) {
			return contracts.ErrNotFound
		}
		if isDefault {
			for i := range dyn {
				if i != pos {
					dyn[i].Default = false
				}
			}
		}
		dyn[pos].Index = index
		dyn[pos].ID = id
		dyn[pos].Host = host
		dyn[pos].Default = isDefault
		dyn[pos].ReservedLabels = domain.CleanStringList(reservedLabels)
		for i := range dyn {
			dyn[i].Index = base + i
		}
		if _, verr := s.validateDomains(dyn); verr != nil {
			return verr
		}
		if err := s.writeDynamicDomains(work, dyn); err != nil {
			return err
		}
		if err := s.recordSettingAuditInUOW(work, actorID, "", map[string]any{
			"scope":  domain.SettingProviderGlobal,
			"name":   fmt.Sprintf("domains.%d", index),
			"action": "updated",
		}); err != nil {
			return err
		}
		updated = contracts.SettingDomain{
			Index:          dyn[pos].Index,
			ID:             dyn[pos].ID,
			Host:           dyn[pos].Host,
			Default:        dyn[pos].Default,
			ReservedLabels: dyn[pos].ReservedLabels,
			Source:         domain.SettingProviderGlobal,
			Locked:         false,
		}
		return nil
	})
	if err == nil {
		s.invalidateCache()
		foundation.Publish(s.stack.Events, ctx, contracts.SettingsChangedEvent{Key: "domains", Scope: "global"})
	}
	return updated, err
}

// DeleteDomain removes a dynamic tunnel domain; config domains return ErrSettingLocked.
func (s *SettingsService) DeleteDomain(ctx context.Context, actorID string, index int) error {
	actorCtx, err := s.stack.BindUser(ctx, actorID)
	if err != nil {
		return contracts.ErrUnauthorized
	}
	if err := s.stack.Authorizer.Authorize(actorCtx, foundation.PermSettingsWrite); err != nil {
		return contracts.ErrForbidden
	}
	base := len(s.stack.Config.Domains)
	if index < base {
		return contracts.ErrSettingLocked
	}
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		dyn, err := s.readDynamicDomains(work)
		if err != nil {
			return err
		}
		pos := index - base
		if pos < 0 || pos >= len(dyn) {
			return contracts.ErrNotFound
		}
		next := make([]storedDomainItem, 0, len(dyn)-1)
		for i, it := range dyn {
			if i == pos {
				continue
			}
			it.Index = base + len(next)
			next = append(next, it)
		}
		if err := s.writeDynamicDomains(work, next); err != nil {
			return err
		}
		return s.recordSettingAuditInUOW(work, actorID, "", map[string]any{
			"scope":   domain.SettingProviderGlobal,
			"name":    fmt.Sprintf("domains.%d", index),
			"action":  "deleted",
			"cleared": true,
		})
	})
	if err == nil {
		s.invalidateCache()
		foundation.Publish(s.stack.Events, ctx, contracts.SettingsChangedEvent{Key: "domains", Scope: "global"})
	}
	return err
}

// String returns the effective string value of setting name.
func (s *SettingsService) String(ctx context.Context, name string) string {
	v, err := s.Get(ctx, name, "")
	if err != nil || !v.HasValue {
		return ""
	}
	return v.Value
}

// Bool returns the effective boolean value of setting name.
func (s *SettingsService) Bool(ctx context.Context, name string) bool {
	return strings.EqualFold(s.String(ctx, name), "true")
}

// Int returns the effective integer value of setting name.
func (s *SettingsService) Int(ctx context.Context, name string) int {
	n, _ := strconv.Atoi(s.String(ctx, name))
	return n
}

// Duration returns the effective duration value of setting name.
func (s *SettingsService) Duration(ctx context.Context, name string) time.Duration {
	d, _ := time.ParseDuration(s.String(ctx, name))
	return d
}

// ByteSize returns the effective byte size value of setting name.
func (s *SettingsService) ByteSize(ctx context.Context, name string) int64 {
	b, err := config.ParseByteSize(s.String(ctx, name))
	if err != nil {
		return 0
	}
	return int64(b)
}

// RemoteAccessAllowed resolves RM-001 (user override -> global default -> "deny").
func (s *SettingsService) RemoteAccessAllowed(ctx context.Context, principalID string) (bool, error) {
	v, err := s.Get(ctx, domain.SettingRemoteAccess, principalID)
	if err != nil {
		return false, err
	}
	return strings.EqualFold(v.Value, "allow"), nil
}

// SetRemoteAccess updates remote.access at global (targetPrincipalID=="") or user scope (requires remote:manage).
func (s *SettingsService) SetRemoteAccess(ctx context.Context, actorID, targetPrincipalID, mode string) error {
	actorCtx, err := s.stack.BindUser(ctx, actorID)
	if err != nil {
		return contracts.ErrUnauthorized
	}
	if err := s.stack.Authorizer.Authorize(actorCtx, foundation.PermRemoteManage); err != nil {
		return contracts.ErrForbidden
	}
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode != "allow" && mode != "deny" {
		return fmt.Errorf("%w: remote.access must be allow or deny", contracts.ErrInvalid)
	}
	layer := globalLayer()
	scopeKind := domain.SettingProviderGlobal
	if strings.TrimSpace(targetPrincipalID) != "" {
		layer = userLayer(strings.TrimSpace(targetPrincipalID))
		scopeKind = domain.SettingProviderUser
	}
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		return s.writeStoredString(work, layer, domain.SettingRemoteAccess, mode)
	})
	if err == nil {
		s.invalidateCache()
		foundation.Publish(s.stack.Events, ctx, contracts.SettingsChangedEvent{
			Key:      domain.SettingRemoteAccess,
			Scope:    scopeKind,
			TargetID: targetPrincipalID,
		})
	}
	return err
}

// ResetRemoteAccess clears remote.access at global or user scope (requires remote:manage).
func (s *SettingsService) ResetRemoteAccess(ctx context.Context, actorID, targetPrincipalID string) error {
	actorCtx, err := s.stack.BindUser(ctx, actorID)
	if err != nil {
		return contracts.ErrUnauthorized
	}
	if err := s.stack.Authorizer.Authorize(actorCtx, foundation.PermRemoteManage); err != nil {
		return contracts.ErrForbidden
	}
	layer := globalLayer()
	scopeKind := domain.SettingProviderGlobal
	if strings.TrimSpace(targetPrincipalID) != "" {
		layer = userLayer(strings.TrimSpace(targetPrincipalID))
		scopeKind = domain.SettingProviderUser
	}
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		return s.deleteStoredKey(work, layer, domain.SettingRemoteAccess)
	})
	if err == nil {
		s.invalidateCache()
		foundation.Publish(s.stack.Events, ctx, contracts.SettingsChangedEvent{
			Key:      domain.SettingRemoteAccess,
			Scope:    scopeKind,
			TargetID: targetPrincipalID,
		})
	}
	return err
}

// DeviceLoginConfirmationRequired resolves AUTH-026 per-user confirmation requirement.
func (s *SettingsService) DeviceLoginConfirmationRequired(ctx context.Context, principalID string) (bool, error) {
	v, err := s.Get(ctx, domain.SettingDeviceLoginConfirmation, principalID)
	if err != nil {
		return false, err
	}
	return strings.EqualFold(v.Value, "true"), nil
}

var _ contracts.SettingsService = (*SettingsService)(nil)
