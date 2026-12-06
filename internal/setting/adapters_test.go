package setting

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/identity/oidc"
)

// adapters_test.go covers the features that keep their own interfaces over
// the setting system: the console's OIDC providers as identity.providers
// items, and the device-login confirmation.

func TestOIDCProviderRegistrationRoundTrips(t *testing.T) {
	s, store := newSettings(t, "identity:\n  providers:\n    - id: corp\n      issuer: https://corp.example.com\n      clientID: c\n")
	o := OIDCStore{Settings: s, Now: func() time.Time { return time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC) }}
	ctx := context.Background()

	rec := oidc.Record{
		ID: "partner", DisplayName: "Partner SSO", Issuer: "https://partner.example.com", ClientID: "p",
		ClientSecret: "s3cret", Enabled: true, Scopes: []string{"openid", "groups"},
		// A group may be a directory DN, commas and all: it stays one group.
		GroupsClaim: "groups", AllowedGroups: []string{"staff", "CN=ops,OU=Groups,DC=corp"},
		AdminGroups:  []string{"CN=admins,OU=Groups,DC=corp"},
		Registration: "approval", CAPEM: "-----BEGIN CERTIFICATE-----", InsecureSkipVerify: false,
	}
	if err := o.Create(ctx, rec); err != nil {
		t.Fatal(err)
	}
	if err := o.Create(ctx, rec); !errors.Is(err, oidc.ErrConflict) {
		t.Errorf("creating the same id again: err = %v, want ErrConflict", err)
	}
	// It lands past the configuration's own provider, which stays the
	// configuration's.
	items := s.Items(ListProviders)
	if len(items) != 2 || items[0].Provider != ProviderConfig || items[1].Index != 1 {
		t.Fatalf("items = %+v", items)
	}
	if raw := store.rows[[3]string{"identity.providers.1.clientSecret", ProviderGlobal, ""}]; strings.Contains(raw, "s3cret") {
		t.Error("the client secret is stored in the clear")
	}
	got, err := o.Get(ctx, "partner")
	if err != nil {
		t.Fatal(err)
	}
	if got.Registration != "approval" || got.ClientSecret != "s3cret" || strings.Join(got.Scopes, " ") != "openid groups" ||
		got.DisplayName != "Partner SSO" || !got.Enabled || got.CreatedAt.IsZero() ||
		strings.Join(got.AllowedGroups, "|") != "staff|CN=ops,OU=Groups,DC=corp" ||
		strings.Join(got.AdminGroups, "|") != "CN=admins,OU=Groups,DC=corp" {
		t.Errorf("round trip = %+v", got)
	}
	list, _ := o.List(ctx)
	if len(list) != 1 || list[0].ID != "partner" {
		t.Errorf("List = %+v, want the stored provider alone", list)
	}

	got.Registration, got.Enabled = "", false
	if err := o.Update(ctx, got); err != nil {
		t.Fatal(err)
	}
	if again, _ := o.Get(ctx, "partner"); again.Registration != "" || again.Enabled {
		t.Errorf("after update registration %q enabled %v, want empty and off", again.Registration, again.Enabled)
	}
	if err := o.Delete(ctx, "partner"); err != nil {
		t.Fatal(err)
	}
	if _, err := o.Get(ctx, "partner"); !errors.Is(err, oidc.ErrNotFound) {
		t.Errorf("after delete: err = %v", err)
	}
	if len(store.rows) != 0 {
		t.Errorf("rows left after delete: %v", store.rows)
	}
}

func TestTheConfirmationFollowsTheAccountThenTheGlobalValue(t *testing.T) {
	s, _ := newSettings(t, "")
	ctx := context.Background()
	c := DeviceLoginConfirmations{Settings: s, Exists: func(_ context.Context, id string) (bool, error) { return id != "ghost", nil }}

	if on, _ := c.DeviceLoginConfirmation(ctx, "p1"); on {
		t.Fatal("the confirmation is on by default")
	}
	s.Set(ctx, ProviderGlobal, "", []Change{{DeviceLoginConfirmation, str("true")}})
	if on, _ := c.DeviceLoginConfirmation(ctx, "p1"); !on {
		t.Error("the global value did not reach an account with none of its own")
	}
	if err := c.SetDeviceLoginConfirmation(ctx, "p1", false); err != nil {
		t.Fatal(err)
	}
	if on, _ := c.DeviceLoginConfirmation(ctx, "p1"); on {
		t.Error("the account's own off did not win over the global on")
	}
	if _, err := c.DeviceLoginConfirmation(ctx, "ghost"); !errors.Is(err, identity.ErrNotFound) {
		t.Errorf("an account that does not exist: err = %v", err)
	}
}
