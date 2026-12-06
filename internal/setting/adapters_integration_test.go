//go:build integration

package setting

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/db"
	"github.com/developers-homelab/qalum/internal/db/dbtest"
)

// A database from before version 17 keeps the console's providers in
// oidc_provider, their secrets sealed with oidc_client_key. They move into the
// setting system once, and the table and the key go.
func TestTheLegacyOIDCProvidersMoveIntoTheSettingSystem(t *testing.T) {
	ctx := context.Background()
	// Every database the server supports: the table being moved was made by
	// each of them, with its own column types.
	store := dbtest.Open(t, nil)
	key, err := store.SecretKey(ctx, db.SecretOIDCClientKey)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := aes.NewCipher(key)
	aead, _ := cipher.NewGCM(block)
	nonce := make([]byte, aead.NonceSize())
	_, _ = rand.Read(nonce)
	sealed := aead.Seal(nonce, nonce, []byte("old-secret"), []byte("legacy"))
	// The column types Ent gave the table before version 17, per database.
	ktype, text, long, blob, args := "text", "text", "text", "blob", "?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?"
	switch dbtest.Backend() {
	case "postgres":
		ktype, text, long, blob = "varchar", "varchar", "varchar", "bytea"
		args = "$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15"
	case "mysql":
		ktype, text, long, blob = "varchar(255)", "varchar(255)", "longtext", "longblob"
	}
	if _, err := store.DB.ExecContext(ctx, `CREATE TABLE oidc_provider (id `+ktype+` PRIMARY KEY, display_name `+long+` NOT NULL,
		issuer `+text+` NOT NULL, client_id `+text+` NOT NULL, client_secret_enc `+blob+` NOT NULL, enabled bool NOT NULL,
		created_at `+text+` NOT NULL, updated_at `+text+` NOT NULL, scopes `+long+` NOT NULL, ca_pem `+long+` NOT NULL,
		insecure_skip_verify bool NOT NULL, groups_claim `+long+` NOT NULL, allowed_groups `+long+` NOT NULL,
		admin_groups `+long+` NOT NULL, registration `+text+` NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO oidc_provider (id, display_name, issuer, client_id, client_secret_enc,
		enabled, created_at, updated_at, scopes, ca_pem, insecure_skip_verify, groups_claim, allowed_groups, admin_groups,
		registration) VALUES (`+args+`)`,
		"legacy", "Legacy", "https://legacy.example.com", "l", sealed, true, "2026-10-01T00:00:00Z", "2026-10-02T00:00:00Z",
		"openid email", "", false, "", "staff\nops team", "CN=admins,OU=Groups,DC=corp", "auto"); err != nil {
		t.Fatal(err)
	}
	settingKey, _ := store.SecretKey(ctx, db.SecretSettingKey)
	s, err := New(ctx, NewEntStore(store.Ent), nil, settingKey)
	if err != nil {
		t.Fatal(err)
	}
	moved, err := MoveLegacyOIDCProviders(ctx, store, s)
	if err != nil || moved != 1 {
		t.Fatalf("moved = %d, err = %v", moved, err)
	}
	got, err := OIDCStore{Settings: s}.Get(ctx, "legacy")
	if err != nil {
		t.Fatal(err)
	}
	// 0.6.0 kept one group per line, so a DN with commas was one group; it
	// still is after the move.
	if got.ClientSecret != "old-secret" || strings.Join(got.AllowedGroups, "|") != "staff|ops team" ||
		strings.Join(got.AdminGroups, "|") != "CN=admins,OU=Groups,DC=corp" ||
		got.Registration != "auto" || strings.Join(got.Scopes, " ") != "openid email" {
		t.Errorf("moved provider = %+v", got)
	}
	if rows, _ := store.LegacyOIDCProviders(ctx); rows != nil {
		t.Errorf("oidc_provider is still there: %v", rows)
	}
	if k, _ := store.LegacyOIDCClientKey(ctx); k != nil {
		t.Error("oidc_client_key is still there")
	}
	if moved, err := MoveLegacyOIDCProviders(ctx, store, s); err != nil || moved != 0 {
		t.Errorf("a second move: moved = %d, err = %v; want nothing", moved, err)
	}
}
