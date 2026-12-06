package console

import (
	"errors"
	"net/http"
	"sort"

	"github.com/developers-homelab/qalum/internal/identity"
	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
	"github.com/developers-homelab/qalum/internal/setting"
)

// settings.go serves the console's settings pages (DESIGN.qalum-settings.md),
// after ABP's setting management: one read and one batch write per scope.
//
//   - scope=user is the caller's own values: what applies to them, with the
//     provider each comes from. They change only the ones their definition
//     lets an account change for itself.
//   - scope=global is the server's values: each definition is shown to whoever
//     holds the permission that manages it, and the deployment-only ones are
//     shown with where they come from but cannot be changed here.
//
// A secret's value never leaves the server; the page learns only whether one
// is set. Settings whose change has effects of its own (Remote, sign-in
// providers) are changed through their own endpoints.

const auditSettingChanged = "setting_changed"

// settingLayerView is one provider's view of a setting.
type settingLayerView struct {
	Provider string `json:"provider"`
	Value    string `json:"value"`
	Has      bool   `json:"has"`
	// Source is where a configuration value came from: file, environment
	// or command line.
	Source string `json:"source,omitempty"`
}

// settingView is one setting as a page shows it.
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

// settingItemView is one list item.
type settingItemView struct {
	Index    int               `json:"index"`
	Provider string            `json:"provider"`
	Fields   map[string]string `json:"fields"`
	// SecretSet names the secret fields that hold a value.
	SecretSet []string `json:"secret_set,omitempty"`
	Writable  bool     `json:"writable"`
}

// settingListView is one list: its fields' definitions and its items.
type settingListView struct {
	Name      string            `json:"name"`
	Group     string            `json:"group"`
	Fields    []settingView     `json:"fields"`
	Items     []settingItemView `json:"items"`
	Writable  bool              `json:"writable"`
	ManagedBy string            `json:"managed_by,omitempty"`
}

func (h *Handler) handleSettings(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.Settings == nil || actor.Principal == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	scope := r.URL.Query().Get("scope")
	if scope != setting.ProviderUser && scope != setting.ProviderGlobal {
		badParam(w, r, "scope", "must be user or global")
		return
	}
	if scope == setting.ProviderGlobal && !canSeeGlobalSettings(actor) {
		srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden,
			"the system settings need the settings:write or remote:manage permission")
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		h.writeSettings(w, r, actor, scope)
	case http.MethodPut:
		h.handleSetSettings(w, r, actor, scope)
	default:
		w.Header().Set("Allow", "GET, HEAD, PUT")
		srverrors.WriteJSON(w, r, http.StatusMethodNotAllowed, srverrors.CodeBadRequest, "")
	}
}

func canSeeGlobalSettings(actor *Actor) bool {
	return actor.Can(identity.PermSettingsWrite) || actor.Can(identity.PermRemoteManage)
}

// visible reports whether a definition belongs on a scope's page for the
// caller.
func visible(d setting.Definition, actor *Actor, scope string) bool {
	if scope == setting.ProviderUser {
		if !d.Allows(setting.ProviderUser) {
			return false
		}
		// RM-003: an account without either Remote permission has no Remote
		// to see.
		if d.Name == setting.RemoteAccess {
			return actor.Can(identity.PermRemoteEnable) || actor.Can(identity.PermRemoteUse)
		}
		return true
	}
	return actor.Can(d.ManagePermission)
}

// writable reports whether the caller may store a value of the definition
// under the scope through this endpoint.
func writable(d setting.Definition, actor *Actor, scope string) bool {
	if d.ManagedBy != "" || !d.Allows(scope) || d.Kind == setting.KindMap {
		return false
	}
	if scope == setting.ProviderUser {
		return d.SelfPermission != "" && actor.Can(d.SelfPermission) && actor.Session != nil
	}
	return actor.Can(d.ManagePermission)
}

func viewOfValue(v setting.Value, actor *Actor, scope string) settingView {
	d := v.Definition
	out := settingView{
		Name: v.Name, Group: d.Group, Kind: string(d.Kind), Enum: d.Enum, Apply: string(d.Apply),
		Providers: d.Providers, Value: v.Value, HasValue: v.Has, Provider: v.Provider,
		Secret: d.Secret, Locked: v.Locked, Writable: writable(d, actor, scope) && !v.Locked,
		ManagedBy: d.ManagedBy,
	}
	// A secret's value never leaves the server; an empty one counts as not
	// set (database.url empty means the embedded SQLite, not a secret).
	if d.Secret {
		out.Value, out.HasValue = "", v.Has && v.Value != ""
	}
	for _, l := range v.Chain {
		lv := settingLayerView{Provider: l.Provider, Value: l.Value, Has: l.Has, Source: l.Source}
		if d.Secret {
			lv.Value, lv.Has = "", l.Has && l.Value != ""
		}
		out.Chain = append(out.Chain, lv)
	}
	return out
}

func (h *Handler) writeSettings(w http.ResponseWriter, r *http.Request, actor *Actor, scope string) {
	defs := h.Settings.Definitions()
	var settings []settingView
	lists := map[string]*settingListView{}
	for _, d := range defs.All() {
		if !visible(d, actor, scope) {
			continue
		}
		if d.List != "" {
			l := lists[d.List]
			if l == nil {
				l = &settingListView{Name: d.List, Group: d.Group, ManagedBy: d.ManagedBy}
				lists[d.List] = l
			}
			v := setting.Value{Name: d.Name, Definition: d, Value: d.Default, Has: d.HasDefault, Provider: setting.ProviderDefault}
			l.Fields = append(l.Fields, viewOfValue(v, actor, scope))
			if writable(d, actor, scope) {
				l.Writable = true
			}
			continue
		}
		var v setting.Value
		var err error
		if scope == setting.ProviderUser {
			v, err = h.Settings.ForUser(r.Context(), d.Name, actor.Principal.ID)
		} else {
			v, err = h.Settings.Get(d.Name)
		}
		if err != nil {
			h.internal(w, r, "read setting "+d.Name, err)
			return
		}
		settings = append(settings, viewOfValue(v, actor, scope))
	}
	var names []string
	for n := range lists {
		names = append(names, n)
	}
	sort.Strings(names)
	out := []settingListView{}
	for _, n := range names {
		l := lists[n]
		secret := map[string]bool{}
		for _, f := range l.Fields {
			if f.Secret {
				secret[fieldOf(f.Name)] = true
			}
		}
		l.Items = []settingItemView{}
		for _, it := range h.Settings.Items(n) {
			iv := settingItemView{Index: it.Index, Provider: it.Provider, Fields: map[string]string{},
				Writable: l.Writable && it.Provider == setting.ProviderGlobal}
			for k, v := range it.Fields {
				if secret[k] {
					if v != "" {
						iv.SecretSet = append(iv.SecretSet, k)
					}
					continue
				}
				iv.Fields[k] = v
			}
			sort.Strings(iv.SecretSet)
			l.Items = append(l.Items, iv)
		}
		out = append(out, *l)
	}
	if settings == nil {
		settings = []settingView{}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"scope": scope, "settings": settings, "lists": out,
		"next_index": nextIndexes(h.Settings, names),
	})
}

// fieldOf is the field name of a list definition: domains.<n>.host is host.
func fieldOf(name string) string {
	for i := len(name) - 1; i >= 0; i-- {
		if name[i] == '.' {
			return name[i+1:]
		}
	}
	return name
}

func nextIndexes(s *setting.Settings, lists []string) map[string]int {
	out := map[string]int{}
	for _, l := range lists {
		out[l] = s.NextIndex(l)
	}
	return out
}

type setSettingsRequest struct {
	// Values maps a setting's name to its new value; null clears the
	// scope's value so the setting inherits again.
	Values map[string]*string `json:"values"`
}

func (h *Handler) handleSetSettings(w http.ResponseWriter, r *http.Request, actor *Actor, scope string) {
	if scope == setting.ProviderUser && actor.Session == nil {
		// A device key is what the personal security settings guard; one that
		// could change them for its account would be guarding itself.
		srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden,
			"change your own settings from the console in a browser")
		return
	}
	var req setSettingsRequest
	if !decodeBody(w, r, &req) {
		return
	}
	defs := h.Settings.Definitions()
	var changes []setting.Change
	var names []string
	for name := range req.Values {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		d, _, ok := defs.Lookup(name)
		if !ok {
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, "no setting named "+name)
			return
		}
		if d.ManagedBy != "" {
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
				name+" is changed on its own page ("+d.ManagedBy+")")
			return
		}
		if !visible(d, actor, scope) || !writable(d, actor, scope) {
			srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden,
				"you cannot change "+name+" here")
			return
		}
		changes = append(changes, setting.Change{Name: name, Value: req.Values[name]})
	}
	key := ""
	if scope == setting.ProviderUser {
		key = actor.Principal.ID
	}
	applied, err := h.Settings.Set(r.Context(), scope, key, changes)
	if err != nil {
		var invalid *setting.InvalidError
		switch {
		case errors.As(err, &invalid):
			writeSettingError(w, r, http.StatusBadRequest, invalid.Name, invalid.Reason)
		case errors.Is(err, setting.ErrLocked):
			srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict,
				"the deployment's configuration sets this item; change it there")
		case errors.Is(err, setting.ErrUnknownSetting), errors.Is(err, setting.ErrProviderNotAllow),
			errors.Is(err, setting.ErrReadOnlyProvider):
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
		default:
			h.internal(w, r, "set settings", err)
		}
		return
	}
	var affected *identity.Principal
	if scope == setting.ProviderUser {
		affected = actor.Principal
	}
	for _, a := range applied {
		detail := map[string]interface{}{"name": a.Name, "provider": scope}
		if a.Secret {
			detail["was_set"], detail["is_set"] = a.HadFrom && a.From != "", a.HasTo && a.To != ""
		} else {
			if a.HadFrom {
				detail["from"] = a.From
			}
			if a.HasTo {
				detail["to"] = a.To
			}
		}
		h.auditAction(r.Context(), actor, affected, auditSettingChanged, detail)
	}
	h.writeSettings(w, r, actor, scope)
}

// writeSettingError answers 400 naming the setting the value was refused for,
// so the page can show the message beside it.
func writeSettingError(w http.ResponseWriter, r *http.Request, status int, name, reason string) {
	writeJSON(w, status, map[string]interface{}{
		"error": string(srverrors.CodeBadRequest), "message": name + ": " + reason, "setting": name,
	})
}
