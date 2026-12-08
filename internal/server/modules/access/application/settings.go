package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/settings"
	"github.com/pangolin-framework/pangolin/security/scope"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/server/foundation"
	"github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	"github.com/developers-homelab/qalum/internal/server/modules/access/domain"
)

const dynamicDomainsSettingKey = "qalum.domains"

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
}

// NewSettingsService initializes Qalum's layered flat-key settings service.
func NewSettingsService(stack *foundation.Stack) *SettingsService {
	s := &SettingsService{
		stack:  stack,
		defs:   domain.NewSettingRegistry(),
		cfgVal: map[string]string{},
		cfgSrc: map[string]string{},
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
			for _, it := range dynDomains {
				if it.Index == index {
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
				layer.Value, layer.Has = val, ok
			}
		case domain.SettingProviderGlobal:
			if !locked {
				val, ok, err := lookupGlobal()
				if err != nil {
					return contracts.SettingValueView{}, err
				}
				layer.Value, layer.Has = val, ok
			}
		case domain.SettingProviderConfig:
			if v, ok := s.cfgVal[name]; ok {
				layer.Value, layer.Has, layer.Source = v, true, s.cfgSrc[name]
			}
		case domain.SettingProviderDefault:
			if def.HasDefault {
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
	return out, err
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
		out, err = s.resolveValue(work, name, def, idx, targetPrincipalID)
		return err
	})
	if err != nil {
		return contracts.SettingValueView{}, err
	}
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
		out, err = s.resolveValue(work, name, def, idx, targetPrincipalID)
		return err
	})
	if err != nil {
		return contracts.SettingValueView{}, err
	}
	foundation.Publish(s.stack.Events, ctx, contracts.SettingsChangedEvent{
		Key:      name,
		Scope:    scopeKind,
		TargetID: targetPrincipalID,
	})
	return out, nil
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
	for _, it := range dyn {
		out = append(out, contracts.SettingDomain{
			Index:          it.Index,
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
func (s *SettingsService) AddDomain(ctx context.Context, actorID, host string, isDefault bool, reservedLabels []string) (contracts.SettingDomain, error) {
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
	var created contracts.SettingDomain
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		all, err := s.listDomainsInUOW(work)
		if err != nil {
			return err
		}
		nextIdx := len(s.stack.Config.Domains)
		for _, d := range all {
			if strings.EqualFold(d.Host, host) {
				return contracts.ErrConflict
			}
			if d.Index >= nextIdx {
				nextIdx = d.Index + 1
			}
		}
		dyn, err := s.readDynamicDomains(work)
		if err != nil {
			return err
		}
		item := storedDomainItem{
			Index:          nextIdx,
			ID:             host,
			Host:           host,
			Default:        isDefault,
			ReservedLabels: domain.CleanStringList(reservedLabels),
		}
		dyn = append(dyn, item)
		if err := s.writeDynamicDomains(work, dyn); err != nil {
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
		foundation.Publish(s.stack.Events, ctx, contracts.SettingsChangedEvent{Key: "domains", Scope: "global"})
	}
	return created, err
}

// UpdateDomain modifies a dynamic tunnel domain; config domains return ErrSettingLocked.
func (s *SettingsService) UpdateDomain(ctx context.Context, actorID string, index int, host string, isDefault bool, reservedLabels []string) (contracts.SettingDomain, error) {
	actorCtx, err := s.stack.BindUser(ctx, actorID)
	if err != nil {
		return contracts.SettingDomain{}, contracts.ErrUnauthorized
	}
	if err := s.stack.Authorizer.Authorize(actorCtx, foundation.PermSettingsWrite); err != nil {
		return contracts.SettingDomain{}, contracts.ErrForbidden
	}
	if index < len(s.stack.Config.Domains) {
		return contracts.SettingDomain{}, contracts.ErrSettingLocked
	}
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return contracts.SettingDomain{}, fmt.Errorf("%w: domain host is required", contracts.ErrInvalid)
	}
	var updated contracts.SettingDomain
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		dyn, err := s.readDynamicDomains(work)
		if err != nil {
			return err
		}
		found := false
		for i := range dyn {
			if dyn[i].Index == index {
				dyn[i].Host = host
				dyn[i].ID = host
				dyn[i].Default = isDefault
				dyn[i].ReservedLabels = domain.CleanStringList(reservedLabels)
				updated = contracts.SettingDomain{
					Index:          dyn[i].Index,
					ID:             dyn[i].ID,
					Host:           dyn[i].Host,
					Default:        dyn[i].Default,
					ReservedLabels: dyn[i].ReservedLabels,
					Source:         domain.SettingProviderGlobal,
					Locked:         false,
				}
				found = true
				break
			}
		}
		if !found {
			return contracts.ErrNotFound
		}
		return s.writeDynamicDomains(work, dyn)
	})
	if err == nil {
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
	if index < len(s.stack.Config.Domains) {
		return contracts.ErrSettingLocked
	}
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		dyn, err := s.readDynamicDomains(work)
		if err != nil {
			return err
		}
		next := make([]storedDomainItem, 0, len(dyn))
		found := false
		for _, it := range dyn {
			if it.Index == index {
				found = true
				continue
			}
			next = append(next, it)
		}
		if !found {
			return contracts.ErrNotFound
		}
		return s.writeDynamicDomains(work, next)
	})
	if err == nil {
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
