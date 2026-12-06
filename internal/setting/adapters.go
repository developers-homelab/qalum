package setting

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/db"
	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/identity/oidc"
)

// adapters.go connects features that keep their own interfaces to the setting
// system: the device-login confirmation (AUTH-026) and the console's OIDC
// providers, which are items of the identity.providers list.

// PrincipalExists answers whether an account exists.
type PrincipalExists func(ctx context.Context, id string) (bool, error)

// DeviceLoginConfirmations is identity.ConfirmationPolicy and the console's
// DeviceLoginSettings over identity.deviceLoginConfirmation: an account's own
// value, else the global one, else off.
type DeviceLoginConfirmations struct {
	Settings *Settings
	Exists   PrincipalExists
}

var _ identity.ConfirmationPolicy = DeviceLoginConfirmations{}

// DeviceLoginConfirmation reports whether approving a device key for the
// account asks for a confirmation code.
func (d DeviceLoginConfirmations) DeviceLoginConfirmation(ctx context.Context, principalID string) (bool, error) {
	if err := d.exists(ctx, principalID); err != nil {
		return false, err
	}
	v, err := d.Settings.ForUser(ctx, DeviceLoginConfirmation, principalID)
	if err != nil {
		return false, err
	}
	return v.Value == "true", nil
}

// SetDeviceLoginConfirmation stores the account's own value. A value equal to
// what it would inherit is cleared, as ABP's setting manager does.
func (d DeviceLoginConfirmations) SetDeviceLoginConfirmation(ctx context.Context, principalID string, on bool) error {
	if err := d.exists(ctx, principalID); err != nil {
		return err
	}
	v := "false"
	if on {
		v = "true"
	}
	_, err := d.Settings.Set(ctx, ProviderUser, principalID, []Change{{Name: DeviceLoginConfirmation, Value: &v}})
	return err
}

func (d DeviceLoginConfirmations) exists(ctx context.Context, id string) error {
	if d.Exists == nil {
		return nil
	}
	ok, err := d.Exists(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return identity.ErrNotFound
	}
	return nil
}

// OIDCStore is the oidc registry's store of console-owned providers: the
// identity.providers items held under the global provider. The items the
// deployment's configuration sets are the registry's configured providers,
// not this store's.
type OIDCStore struct {
	Settings *Settings
	Now      func() time.Time
}

var _ oidc.Store = OIDCStore{}

func (o OIDCStore) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func recordOf(it Item) oidc.Record {
	f := it.Fields
	r := oidc.Record{
		ID: f["id"], DisplayName: f["displayName"], Issuer: f["issuer"], ClientID: f["clientID"],
		ClientSecret: f["clientSecret"], Enabled: f["enabled"] != "false",
		Scopes: splitList(f["scopes"]), GroupsClaim: f["groupsClaim"],
		AllowedGroups: lines(f["allowedGroups"]), AdminGroups: lines(f["adminGroups"]),
		Registration: f["registration"], CAPEM: f["caPEM"], InsecureSkipVerify: f["insecureSkipVerify"] == "true",
	}
	r.CreatedAt, _ = time.Parse(time.RFC3339Nano, f["createdAt"])
	r.UpdatedAt, _ = time.Parse(time.RFC3339Nano, f["updatedAt"])
	return r
}

// List returns the stored providers, oldest first.
func (o OIDCStore) List(context.Context) ([]oidc.Record, error) {
	var out []oidc.Record
	for _, it := range o.Settings.Items(ListProviders) {
		if it.Provider == ProviderGlobal {
			out = append(out, recordOf(it))
		}
	}
	return out, nil
}

func (o OIDCStore) find(id string) (Item, bool) {
	for _, it := range o.Settings.Items(ListProviders) {
		if it.Provider == ProviderGlobal && it.Fields["id"] == id {
			return it, true
		}
	}
	return Item{}, false
}

// Get returns one stored provider, or oidc.ErrNotFound.
func (o OIDCStore) Get(_ context.Context, id string) (oidc.Record, error) {
	it, ok := o.find(id)
	if !ok {
		return oidc.Record{}, oidc.ErrNotFound
	}
	return recordOf(it), nil
}

func (o OIDCStore) fields(index int, r oidc.Record, withIdentity bool) []Change {
	set := func(field, v string) Change {
		return Change{Name: ItemName(ListProviders, index, field), Value: &v}
	}
	opt := func(field, v string) Change {
		if v == "" {
			return Change{Name: ItemName(ListProviders, index, field)}
		}
		return set(field, v)
	}
	out := []Change{
		opt("displayName", r.DisplayName),
		set("clientID", r.ClientID),
		opt("clientSecret", r.ClientSecret),
		set("enabled", fmt.Sprint(r.Enabled)),
		opt("scopes", strings.Join(r.Scopes, ",")),
		opt("groupsClaim", r.GroupsClaim),
		// One group per line: a group may be a DN with commas in it.
		opt("allowedGroups", strings.Join(r.AllowedGroups, config.ListSeparator("identity.providers.<n>.allowedGroups"))),
		opt("adminGroups", strings.Join(r.AdminGroups, config.ListSeparator("identity.providers.<n>.adminGroups"))),
		opt("registration", r.Registration),
		opt("caPEM", r.CAPEM),
		set("insecureSkipVerify", fmt.Sprint(r.InsecureSkipVerify)),
		set("updatedAt", r.UpdatedAt.UTC().Format(time.RFC3339Nano)),
	}
	if withIdentity {
		out = append(out, set("id", r.ID), set("issuer", r.Issuer),
			set("createdAt", r.CreatedAt.UTC().Format(time.RFC3339Nano)))
	}
	return out
}

// Create stores a provider as a new item; a taken id is oidc.ErrConflict.
func (o OIDCStore) Create(ctx context.Context, r oidc.Record) error {
	if _, ok := o.find(r.ID); ok {
		return oidc.ErrConflict
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = o.now()
	}
	if r.UpdatedAt.IsZero() {
		r.UpdatedAt = r.CreatedAt
	}
	_, err := o.Settings.Set(ctx, ProviderGlobal, "", o.fields(o.Settings.NextIndex(ListProviders), r, true))
	return err
}

// Update rewrites every field but the id, the issuer and the creation time.
func (o OIDCStore) Update(ctx context.Context, r oidc.Record) error {
	it, ok := o.find(r.ID)
	if !ok {
		return oidc.ErrNotFound
	}
	if r.UpdatedAt.IsZero() {
		r.UpdatedAt = o.now()
	}
	_, err := o.Settings.Set(ctx, ProviderGlobal, "", o.fields(it.Index, r, false))
	return err
}

// Delete removes a stored provider's item.
func (o OIDCStore) Delete(ctx context.Context, id string) error {
	it, ok := o.find(id)
	if !ok {
		return oidc.ErrNotFound
	}
	var clear []Change
	for _, field := range o.Settings.Definitions().Fields(ListProviders) {
		name := ItemName(ListProviders, it.Index, field)
		// Only the fields a stored item can hold: labels and the retired
		// redirectURL are the configuration file's alone.
		if d, _, ok := o.Settings.Definitions().Lookup(name); ok && d.Allows(ProviderGlobal) && d.Kind != KindMap {
			clear = append(clear, Change{Name: name})
		}
	}
	_, err := o.Settings.Set(ctx, ProviderGlobal, "", clear)
	return err
}

// MoveLegacyOIDCProviders moves the rows of the oidc_provider table versions
// before 17 used into identity.providers items, then drops the table and the
// key it sealed client secrets with. A row already moved is not moved again,
// so a move that stopped half way finishes on the next start.
func MoveLegacyOIDCProviders(ctx context.Context, store *db.Store, s *Settings) (int, error) {
	rows, err := store.LegacyOIDCProviders(ctx)
	if err != nil || rows == nil {
		return 0, err
	}
	key, err := store.LegacyOIDCClientKey(ctx)
	if err != nil {
		return 0, err
	}
	var aead cipher.AEAD
	if len(key) > 0 {
		block, err := aes.NewCipher(key)
		if err != nil {
			return 0, err
		}
		if aead, err = cipher.NewGCM(block); err != nil {
			return 0, err
		}
	}
	o := OIDCStore{Settings: s}
	moved := 0
	for _, row := range rows {
		if _, ok := o.find(row.ID); ok {
			continue
		}
		secret := ""
		if len(row.ClientSecretSealed) > 0 {
			if aead == nil {
				return moved, fmt.Errorf("oidc provider %q: its client secret is sealed and %s is gone", row.ID, db.SecretOIDCClientKey)
			}
			n := aead.NonceSize()
			if len(row.ClientSecretSealed) < n {
				return moved, errors.New("oidc provider " + row.ID + ": sealed secret is truncated")
			}
			plain, err := aead.Open(nil, row.ClientSecretSealed[:n], row.ClientSecretSealed[n:], []byte(row.ID))
			if err != nil {
				return moved, fmt.Errorf("oidc provider %q: client secret does not open", row.ID)
			}
			secret = string(plain)
		}
		r := oidc.Record{
			ID: row.ID, DisplayName: row.DisplayName, Issuer: row.Issuer, ClientID: row.ClientID,
			ClientSecret: secret, Enabled: row.Enabled, Scopes: strings.Fields(row.Scopes),
			GroupsClaim: row.GroupsClaim, AllowedGroups: lines(row.AllowedGroups), AdminGroups: lines(row.AdminGroups),
			Registration: row.Registration, CAPEM: row.CAPEM, InsecureSkipVerify: row.InsecureSkipVerify,
		}
		r.CreatedAt, _ = time.Parse(time.RFC3339Nano, row.CreatedAt)
		r.UpdatedAt, _ = time.Parse(time.RFC3339Nano, row.UpdatedAt)
		if err := o.Create(ctx, r); err != nil {
			return moved, fmt.Errorf("oidc provider %q: %w", row.ID, err)
		}
		moved++
	}
	return moved, store.DropLegacyOIDCProviders(ctx)
}

func lines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}
