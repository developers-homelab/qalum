package console

import (
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/developers-homelab/qalum/internal/logging"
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
	if !onlyKnownParams(w, r, "scope") {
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
		if strings.HasPrefix(v.Name, "domains.") || strings.HasPrefix(v.Name, "identity.providers.") {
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
		domainProviders := []string{"global", "config", "default"}
		lists = append(lists, settingListView{
			Name:     "domains",
			Group:    "tunnels",
			Writable: true,
			Fields: []settingView{
				{Name: "domains.<n>.id", Group: "tunnels", Kind: "string", Apply: "immediately", Providers: domainProviders, Writable: true, Chain: []settingLayerView{}},
				{Name: "domains.<n>.host", Group: "tunnels", Kind: "string", Apply: "immediately", Providers: domainProviders, Writable: true, Chain: []settingLayerView{}},
				{Name: "domains.<n>.default", Group: "tunnels", Kind: "bool", Apply: "immediately", Providers: domainProviders, Writable: true, Chain: []settingLayerView{}},
				{Name: "domains.<n>.reservedLabels", Group: "tunnels", Kind: "list", Apply: "immediately", Providers: domainProviders, Writable: true, Chain: []settingLayerView{}},
			},
			Items: items,
		})

		provItems := []settingItemView{}
		if h.Access != nil {
			if provs, perr := h.Access.ListOIDCProviders(r.Context()); perr == nil {
				provItems = make([]settingItemView, 0, len(provs))
				for i, p := range provs {
					provSource := "global"
					if p.Source == accesscontracts.OIDCSourceConfig {
						provSource = "config"
					}
					var secretSet []string
					if p.HasSecret {
						secretSet = []string{"clientSecret"}
					}
					provItems = append(provItems, settingItemView{
						Index:     i,
						Provider:  provSource,
						Writable:  false,
						SecretSet: secretSet,
						Fields: map[string]string{
							"id":            p.ID,
							"issuer":        p.Issuer,
							"clientID":      p.ClientID,
							"scopes":        strings.Join(p.Scopes, ", "),
							"groupsClaim":   p.GroupsClaim,
							"allowedGroups": strings.Join(p.AllowedGroups, ", "),
							"adminGroups":   strings.Join(p.AdminGroups, ", "),
							"registration":  p.Registration,
						},
					})
				}
			}
		}
		nextIndex["identity.providers"] = len(provItems)
		oidcProviders := []string{"global", "config", "default"}
		lists = append(lists, settingListView{
			Name:      "identity.providers",
			Group:     "identity",
			Writable:  false,
			ManagedBy: "oidc",
			Fields: []settingView{
				{Name: "identity.providers.<n>.id", Group: "identity", Kind: "string", Apply: "next_sign_in", Providers: oidcProviders, Writable: false, ManagedBy: "oidc", Chain: []settingLayerView{}},
				{Name: "identity.providers.<n>.issuer", Group: "identity", Kind: "string", Apply: "next_sign_in", Providers: oidcProviders, Writable: false, ManagedBy: "oidc", Chain: []settingLayerView{}},
				{Name: "identity.providers.<n>.clientID", Group: "identity", Kind: "string", Apply: "next_sign_in", Providers: oidcProviders, Writable: false, ManagedBy: "oidc", Chain: []settingLayerView{}},
				{Name: "identity.providers.<n>.clientSecret", Group: "identity", Kind: "string", Apply: "next_sign_in", Providers: oidcProviders, Secret: true, Writable: false, ManagedBy: "oidc", Chain: []settingLayerView{}},
				{Name: "identity.providers.<n>.scopes", Group: "identity", Kind: "list", Apply: "next_sign_in", Providers: oidcProviders, Writable: false, ManagedBy: "oidc", Chain: []settingLayerView{}},
				{Name: "identity.providers.<n>.groupsClaim", Group: "identity", Kind: "string", Apply: "next_sign_in", Providers: oidcProviders, Writable: false, ManagedBy: "oidc", Chain: []settingLayerView{}},
				{Name: "identity.providers.<n>.allowedGroups", Group: "identity", Kind: "list", Apply: "next_sign_in", Providers: oidcProviders, Writable: false, ManagedBy: "oidc", Chain: []settingLayerView{}},
				{Name: "identity.providers.<n>.adminGroups", Group: "identity", Kind: "list", Apply: "next_sign_in", Providers: oidcProviders, Writable: false, ManagedBy: "oidc", Chain: []settingLayerView{}},
				{Name: "identity.providers.<n>.registration", Group: "identity", Kind: "enum", Enum: []string{"", "approval", "auto", "disabled"}, Apply: "next_sign_in", Providers: oidcProviders, Writable: false, ManagedBy: "oidc", Chain: []settingLayerView{}},
			},
			Items: provItems,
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
	batch := accesscontracts.SettingsBatchRequest{}
	for _, name := range names {
		if strings.HasPrefix(name, "domains.") {
			idx, field, ok := parseDomainSettingKey(name)
			if !ok {
				h.writeSettingWriteError(w, r, name, accesscontracts.ErrSettingUnknown)
				return
			}
			if domainOps[idx] == nil {
				domainOps[idx] = map[string]*string{}
			}
			domainOps[idx][field] = req.Values[name]
		} else {
			batch.Scalars = append(batch.Scalars, accesscontracts.SettingBatchScalar{
				Name:  name,
				Value: req.Values[name],
			})
		}
	}

	if len(domainOps) > 0 {
		if scopeName != scopeGlobal || !actor.Can(foundation.PermSettingsWrite) {
			h.writeSettingWriteError(w, r, "domains", accesscontracts.ErrForbidden)
			return
		}
		parsedDomains, ok := h.buildDomainBatchOps(w, r, domainOps)
		if !ok {
			return
		}
		batch.Domains = parsedDomains
	}

	if err := h.Settings.ApplyBatch(r.Context(), actor.Account.ID, scopeName, targetID, batch); err != nil {
		h.writeSettingWriteError(w, r, "", err)
		return
	}

	h.writeSettings(w, r, actor, scopeName)
}

func (h *Handler) buildDomainBatchOps(w http.ResponseWriter, r *http.Request, ops map[int]map[string]*string) ([]accesscontracts.SettingBatchDomain, bool) {
	existing, err := h.Settings.ListDomains(r.Context())
	if err != nil {
		h.internal(w, r, "list domains", err)
		return nil, false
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

	out := make([]accesscontracts.SettingBatchDomain, 0, len(indices))
	for _, idx := range indices {
		fields := ops[idx]
		cur, exists := byIdx[idx]
		domKey := fmt.Sprintf("domains.%d", idx)
		if exists && cur.Locked {
			lockedKey := domKey
			if _, ok := fields["host"]; ok {
				lockedKey = domKey + ".host"
			} else {
				for _, f := range []string{"id", "default", "reservedLabels"} {
					if _, ok := fields[f]; ok {
						lockedKey = domKey + "." + f
						break
					}
				}
			}
			h.writeSettingWriteError(w, r, lockedKey, accesscontracts.ErrSettingLocked)
			return nil, false
		}

		hostPtr, hasHost := fields["host"]
		if hasHost && hostPtr == nil {
			allNil := true
			for _, v := range fields {
				if v != nil {
					allNil = false
					break
				}
			}
			if !allNil {
				h.writeSettingWriteError(w, r, domKey+".host",
					fmt.Errorf("%w: domain host is required", accesscontracts.ErrInvalid))
				return nil, false
			}
			if exists && h.Live != nil && h.Live.Count() > 0 {
				h.writeSettingWriteError(w, r, domKey,
					fmt.Errorf("%w: a tunnel domain cannot be removed while tunnels are open", accesscontracts.ErrInvalid))
				return nil, false
			}
			out = append(out, accesscontracts.SettingBatchDomain{Index: idx, Delete: true})
			continue
		}

		op := accesscontracts.SettingBatchDomain{Index: idx}
		if p, ok := fields["id"]; ok {
			v := ""
			if p != nil {
				v = strings.TrimSpace(*p)
			}
			op.ID = &v
		}
		if hasHost {
			v := strings.TrimSpace(*hostPtr)
			op.Host = &v
		}
		if p, ok := fields["default"]; ok {
			if p == nil {
				f := false
				op.Default = &f
			} else {
				switch strings.ToLower(strings.TrimSpace(*p)) {
				case "true":
					t := true
					op.Default = &t
				case "false":
					f := false
					op.Default = &f
				default:
					h.writeSettingWriteError(w, r, domKey+".default",
						fmt.Errorf("%w: %s.default must be true or false", accesscontracts.ErrInvalid, domKey))
					return nil, false
				}
			}
		}
		if p, ok := fields["reservedLabels"]; ok {
			labels := []string{}
			if p != nil {
				for _, tok := range strings.Split(*p, ",") {
					if t := strings.TrimSpace(tok); t != "" {
						labels = append(labels, t)
					}
				}
			}
			op.ReservedLabels = &labels
		}
		out = append(out, op)
	}
	return out, true
}

func (h *Handler) writeSettingErrorJSON(w http.ResponseWriter, r *http.Request, status int, code srverrors.ErrorCode, msg, settingName string) {
	reqID := logging.CorrelationFrom(r.Context())
	w.Header().Set("X-Qalum-Request-Id", reqID)
	body := map[string]any{
		"error":   code,
		"code":    status,
		"message": msg,
	}
	if reqID != "" {
		body["request_id"] = reqID
	}
	if settingName != "" {
		body["setting"] = settingName
	}
	writeJSON(w, status, body)
}

func (h *Handler) writeSettingWriteError(w http.ResponseWriter, r *http.Request, name string, err error) {
	var swe *accesscontracts.SettingWriteError
	if errors.As(err, &swe) && swe.Setting != "" {
		name = swe.Setting
	}
	switch {
	case errors.Is(err, accesscontracts.ErrSettingUnknown):
		h.writeSettingErrorJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, "no setting named "+name, name)
	case errors.Is(err, accesscontracts.ErrSettingManagedByFeature):
		h.writeSettingErrorJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, name+" is managed on its own page", name)
	case errors.Is(err, accesscontracts.ErrSettingLocked):
		h.writeSettingErrorJSON(w, r, http.StatusConflict, srverrors.CodeConflict,
			"the deployment's configuration sets this item; change it there", name)
	case errors.Is(err, accesscontracts.ErrSettingReadOnly), errors.Is(err, accesscontracts.ErrForbidden):
		h.writeSettingErrorJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden, "you cannot change "+name+" here", name)
	case errors.Is(err, accesscontracts.ErrNotFound):
		h.writeSettingErrorJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no such setting item", name)
	case errors.Is(err, accesscontracts.ErrConflict):
		h.writeSettingErrorJSON(w, r, http.StatusConflict, srverrors.CodeConflict, err.Error(), name)
	case errors.Is(err, accesscontracts.ErrInvalid):
		h.writeSettingErrorJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error(), name)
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
	if err != nil || idx < 0 || strconv.Itoa(idx) != parts[1] {
		return 0, "", false
	}
	switch parts[2] {
	case "id", "host", "default", "reservedLabels":
		return idx, parts[2], true
	default:
		return 0, "", false
	}
}
