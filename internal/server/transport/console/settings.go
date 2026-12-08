package console

import (
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"

	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
	"github.com/developers-homelab/qalum/internal/server/foundation"
	accesscontracts "github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
)

const (
	scopeUser   = "user"
	scopeGlobal = "global"
)

type settingLayerView struct {
	Provider string `json:"provider"`
	Value    string `json:"value"`
	Has      bool   `json:"has"`
	Source   string `json:"source,omitempty"`
}

type settingView struct {
	Name      string             `json:"name"`
	Group     string             `json:"group"`
	Kind      string             `json:"kind"`
	Enum      []string           `json:"enum,omitempty"`
	Apply     string             `json:"apply"`
	Providers []string           `json:"providers"`
	Value     string             `json:"value"`
	HasValue  bool               `json:"has_value"`
	Provider  string             `json:"provider"`
	Secret    bool               `json:"secret"`
	Locked    bool               `json:"locked"`
	Writable  bool               `json:"writable"`
	ManagedBy string             `json:"managed_by,omitempty"`
	Chain     []settingLayerView `json:"chain"`
}

type settingItemView struct {
	Index     int               `json:"index"`
	Provider  string            `json:"provider"`
	Fields    map[string]string `json:"fields"`
	SecretSet []string          `json:"secret_set,omitempty"`
	Writable  bool              `json:"writable"`
}

type settingListView struct {
	Name      string            `json:"name"`
	Group     string            `json:"group"`
	Fields    []settingView     `json:"fields"`
	Items     []settingItemView `json:"items"`
	Writable  bool              `json:"writable"`
	ManagedBy string            `json:"managed_by,omitempty"`
}

func (h *Handler) handleSettings(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.Settings == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	scopeName := r.URL.Query().Get("scope")
	if scopeName != scopeUser && scopeName != scopeGlobal {
		badParam(w, r, "scope", "must be user or global")
		return
	}
	if scopeName == scopeGlobal && !actor.Can(foundation.PermSettingsWrite) && !actor.Can(foundation.PermRemoteManage) {
		srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden,
			"the system settings need the settings:write or remote:manage permission")
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		h.writeSettings(w, r, actor, scopeName)
	case http.MethodPut:
		h.handleSetSettings(w, r, actor, scopeName)
	default:
		h.methodNotAllowed(w, r, http.MethodGet, http.MethodHead, http.MethodPut)
	}
}

func settingVisibleFor(v accesscontracts.SettingValueView, actor *Actor, scopeName string) bool {
	if scopeName == scopeUser {
		if !containsString(v.Providers, scopeUser) {
			return false
		}
		if v.Name == "remote.access" {
			return actor.Can(foundation.PermRemoteEnable) || actor.Can(foundation.PermRemoteUse)
		}
		return true
	}
	if v.ManagePermission != "" {
		return actor.Can(v.ManagePermission)
	}
	return actor.Can(foundation.PermSettingsWrite)
}

func settingWritableFor(v accesscontracts.SettingValueView, actor *Actor, scopeName string) bool {
	if v.ManagedBy != "" || !containsString(v.Providers, scopeName) || v.Kind == "map" || v.Locked {
		return false
	}
	if scopeName == scopeUser {
		return v.SelfPermission != "" && actor.Can(v.SelfPermission) && actor.SessionID != ""
	}
	if v.ManagePermission != "" {
		return actor.Can(v.ManagePermission)
	}
	return actor.Can(foundation.PermSettingsWrite)
}

func toSettingView(v accesscontracts.SettingValueView, actor *Actor, scopeName string) settingView {
	out := settingView{
		Name:      v.Name,
		Group:     v.Group,
		Kind:      v.Kind,
		Enum:      v.Enum,
		Apply:     v.Apply,
		Providers: v.Providers,
		Value:     v.Value,
		HasValue:  v.HasValue,
		Provider:  v.Provider,
		Secret:    v.Secret,
		Locked:    v.Locked,
		Writable:  settingWritableFor(v, actor, scopeName),
		ManagedBy: v.ManagedBy,
		Chain:     make([]settingLayerView, 0, len(v.Chain)),
	}
	if v.Secret {
		out.Value = ""
	}
	for _, l := range v.Chain {
		lv := settingLayerView{
			Provider: l.Provider,
			Value:    l.Value,
			Has:      l.Has,
			Source:   l.Source,
		}
		if v.Secret {
			lv.Value = ""
		}
		out.Chain = append(out.Chain, lv)
	}
	return out
}

func (h *Handler) writeSettings(w http.ResponseWriter, r *http.Request, actor *Actor, scopeName string) {
	targetID := ""
	if scopeName == scopeUser {
		targetID = actor.Account.ID
	}
	all, err := h.Settings.List(r.Context(), actor.Account.ID, targetID)
	if err != nil {
		h.internal(w, r, "list settings", err)
		return
	}
	scalars := make([]settingView, 0, len(all))
	for _, v := range all {
		if strings.HasPrefix(v.Name, "domains.") {
			continue
		}
		if !settingVisibleFor(v, actor, scopeName) {
			continue
		}
		scalars = append(scalars, toSettingView(v, actor, scopeName))
	}

	lists := []settingListView{}
	nextIndex := map[string]int{}
	if scopeName == scopeGlobal && actor.Can(foundation.PermSettingsWrite) {
		domains, err := h.Settings.ListDomains(r.Context())
		if err != nil {
			h.internal(w, r, "list domain settings", err)
			return
		}
		items := make([]settingItemView, 0, len(domains))
		maxIdx := -1
		for _, d := range domains {
			if d.Index > maxIdx {
				maxIdx = d.Index
			}
			defStr := "false"
			if d.Default {
				defStr = "true"
			}
			items = append(items, settingItemView{
				Index:    d.Index,
				Provider: d.Source,
				Writable: !d.Locked,
				Fields: map[string]string{
					"id":             d.ID,
					"host":           d.Host,
					"default":        defStr,
					"reservedLabels": strings.Join(d.ReservedLabels, ", "),
				},
			})
		}
		nextIndex["domains"] = maxIdx + 1
		lists = append(lists, settingListView{
			Name:     "domains",
			Group:    "domains",
			Writable: true,
			Fields: []settingView{
				{Name: "domains.<n>.id", Group: "domains", Kind: "string", Apply: "live", Providers: []string{"global", "config"}, Writable: true},
				{Name: "domains.<n>.host", Group: "domains", Kind: "string", Apply: "live", Providers: []string{"global", "config"}, Writable: true},
				{Name: "domains.<n>.default", Group: "domains", Kind: "bool", Apply: "live", Providers: []string{"global", "config"}, Writable: true},
				{Name: "domains.<n>.reservedLabels", Group: "domains", Kind: "stringList", Apply: "live", Providers: []string{"global", "config"}, Writable: true},
			},
			Items: items,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"scope":      scopeName,
		"settings":   scalars,
		"lists":      lists,
		"next_index": nextIndex,
	})
}

type setSettingsRequest struct {
	Values map[string]*string `json:"values"`
}

func (h *Handler) handleSetSettings(w http.ResponseWriter, r *http.Request, actor *Actor, scopeName string) {
	if scopeName == scopeUser && actor.SessionID == "" {
		srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden,
			"change your own settings from the console in a browser")
		return
	}
	var req setSettingsRequest
	if !decodeBody(w, r, &req) {
		return
	}
	targetID := ""
	if scopeName == scopeUser {
		targetID = actor.Account.ID
	}

	names := make([]string, 0, len(req.Values))
	for name := range req.Values {
		names = append(names, name)
	}
	sort.Strings(names)

	// Separate domain list mutations from scalar settings.
	domainOps := map[int]map[string]*string{}
	var scalarNames []string
	for _, name := range names {
		if idx, field, ok := parseDomainSettingKey(name); ok {
			if domainOps[idx] == nil {
				domainOps[idx] = map[string]*string{}
			}
			domainOps[idx][field] = req.Values[name]
		} else {
			scalarNames = append(scalarNames, name)
		}
	}

	// Process domain list updates first.
	if len(domainOps) > 0 {
		if scopeName != scopeGlobal || !actor.Can(foundation.PermSettingsWrite) {
			srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden, "you cannot change domains here")
			return
		}
		if !h.applyDomainSettingOps(w, r, actor, domainOps) {
			return
		}
	}

	// Process scalar setting updates/resets.
	for _, name := range scalarNames {
		valPtr := req.Values[name]
		var err error
		if valPtr == nil {
			_, err = h.Settings.Reset(r.Context(), actor.Account.ID, scopeName, targetID, name)
		} else {
			_, err = h.Settings.Set(r.Context(), actor.Account.ID, scopeName, targetID, name, *valPtr)
		}
		if err != nil {
			h.writeSettingWriteError(w, r, name, err)
			return
		}
		if h.Access != nil {
			detail := map[string]any{"actor_id": actor.Account.ID, "scope": scopeName, "name": name}
			if valPtr == nil {
				detail["cleared"] = true
			}
			_ = h.Access.RecordAudit(r.Context(), targetID, "", "setting_changed", detail)
		}
	}

	h.writeSettings(w, r, actor, scopeName)
}

func (h *Handler) applyDomainSettingOps(w http.ResponseWriter, r *http.Request, actor *Actor, ops map[int]map[string]*string) bool {
	existing, err := h.Settings.ListDomains(r.Context())
	if err != nil {
		h.internal(w, r, "list domains", err)
		return false
	}
	byIdx := map[int]accesscontracts.SettingDomain{}
	for _, d := range existing {
		byIdx[d.Index] = d
	}

	indices := make([]int, 0, len(ops))
	for idx := range ops {
		indices = append(indices, idx)
	}
	sort.Ints(indices)

	for _, idx := range indices {
		fields := ops[idx]
		cur, exists := byIdx[idx]
		if exists && cur.Locked {
			srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict,
				"the deployment's configuration sets this item; change it there")
			return false
		}
		allNil := true
		for _, v := range fields {
			if v != nil {
				allNil = false
				break
			}
		}
		if allNil {
			if !exists {
				continue
			}
			if h.Live != nil && h.Live.Count() > 0 {
				srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
					"a tunnel domain cannot be removed while tunnels are open")
				return false
			}
			if err := h.Settings.DeleteDomain(r.Context(), actor.Account.ID, idx); err != nil {
				h.writeSettingWriteError(w, r, "domains", err)
				return false
			}
			continue
		}

		host := cur.Host
		isDef := cur.Default
		reserved := cur.ReservedLabels
		if p, ok := fields["host"]; ok && p != nil {
			host = strings.TrimSpace(*p)
		}
		if p, ok := fields["default"]; ok && p != nil {
			isDef = strings.EqualFold(strings.TrimSpace(*p), "true")
		}
		if p, ok := fields["reservedLabels"]; ok && p != nil {
			reserved = nil
			for _, tok := range strings.Split(*p, ",") {
				if t := strings.TrimSpace(tok); t != "" {
					reserved = append(reserved, t)
				}
			}
		}
		if exists {
			if _, err := h.Settings.UpdateDomain(r.Context(), actor.Account.ID, idx, host, isDef, reserved); err != nil {
				h.writeSettingWriteError(w, r, "domains", err)
				return false
			}
		} else {
			if _, err := h.Settings.AddDomain(r.Context(), actor.Account.ID, host, isDef, reserved); err != nil {
				h.writeSettingWriteError(w, r, "domains", err)
				return false
			}
		}
	}
	return true
}

func (h *Handler) writeSettingWriteError(w http.ResponseWriter, r *http.Request, name string, err error) {
	switch {
	case errors.Is(err, accesscontracts.ErrSettingUnknown):
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, "no setting named "+name)
	case errors.Is(err, accesscontracts.ErrSettingManagedByFeature):
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, name+" is managed on its own page")
	case errors.Is(err, accesscontracts.ErrSettingLocked):
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict,
			"the deployment's configuration sets this item; change it there")
	case errors.Is(err, accesscontracts.ErrSettingReadOnly), errors.Is(err, accesscontracts.ErrForbidden):
		srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden, "you cannot change "+name+" here")
	case errors.Is(err, accesscontracts.ErrConflict):
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, err.Error())
	case errors.Is(err, accesscontracts.ErrInvalid):
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
	default:
		h.internal(w, r, "set setting "+name, err)
	}
}

func parseDomainSettingKey(name string) (int, string, bool) {
	if !strings.HasPrefix(name, "domains.") {
		return 0, "", false
	}
	parts := strings.Split(name, ".")
	if len(parts) != 3 {
		return 0, "", false
	}
	idx, err := strconv.Atoi(parts[1])
	if err != nil || idx < 0 {
		return 0, "", false
	}
	switch parts[2] {
	case "id", "host", "default", "reservedLabels":
		return idx, parts[2], true
	default:
		return 0, "", false
	}
}
