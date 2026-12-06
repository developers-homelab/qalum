package db

import (
	"context"
	"database/sql"
	"fmt"

	"entgo.io/ent/dialect"

	"github.com/developers-homelab/qalum/internal/db/ent/serversecret"
	"github.com/developers-homelab/qalum/internal/db/ent/settingvalue"
)

// settings_carry.go moves the settings earlier versions kept in places of
// their own into setting_value (version 17, DESIGN.qalum-settings.md):
//
//   - server_setting's remote.default becomes the global value of
//     remote.access;
//   - principal.remote_access, where it is allow or deny, becomes the
//     account's own value of remote.access (follow means no value of its own);
//   - principal.device_login_confirmation, where it is on, becomes the
//     account's own identity.deviceLoginConfirmation.
//
// A value equal to the setting's built-in default is not carried, as ABP's
// setting manager would not store it: remote.default = deny and a confirmation
// that is off are what the defaults already say. The OIDC providers an
// administrator added move later, at start-up, where the configuration's
// providers are known (LegacyOIDCProviders).

const (
	settingRemoteAccess   = "remote.access"
	settingConfirmation   = "identity.deviceLoginConfirmation"
	settingProviderGlobal = "global"
	settingProviderUser   = "user"
)

func (s *Store) carryOverSettings(ctx context.Context) error {
	put := func(name, provider, key, value string) error {
		return ignoreConflict(s.Ent.SettingValue.Create().
			SetName(name).SetProvider(provider).SetProviderKey(key).SetValue(value).
			OnConflictColumns(settingvalue.FieldName, settingvalue.FieldProvider, settingvalue.FieldProviderKey).
			DoNothing().Exec(ctx))
	}
	if ok, err := s.tableExists(ctx, "server_setting"); err != nil {
		return fmt.Errorf("carry over server_setting: %w", err)
	} else if ok {
		var v string
		err := s.DB.QueryRowContext(ctx, s.rebind(`SELECT value FROM server_setting WHERE `+s.quote("key")+` = ?`), "remote.default").Scan(&v)
		switch {
		case err == sql.ErrNoRows:
		case err != nil:
			return fmt.Errorf("carry over remote.default: %w", err)
		case v == "allow":
			if err := put(settingRemoteAccess, settingProviderGlobal, "", v); err != nil {
				return fmt.Errorf("carry over remote.default: %w", err)
			}
		}
	}
	if ok, err := s.columnExists(ctx, "principal", "remote_access"); err != nil {
		return fmt.Errorf("carry over remote_access: %w", err)
	} else if ok {
		pairs, err := s.queryPairs(ctx, `SELECT id, remote_access FROM principal WHERE remote_access IN ('allow', 'deny')`)
		if err != nil {
			return fmt.Errorf("carry over remote_access: %w", err)
		}
		for _, p := range pairs {
			if err := put(settingRemoteAccess, settingProviderUser, p[0], p[1]); err != nil {
				return fmt.Errorf("carry over remote_access of %s: %w", p[0], err)
			}
		}
	}
	if ok, err := s.columnExists(ctx, "principal", "device_login_confirmation"); err != nil {
		return fmt.Errorf("carry over device_login_confirmation: %w", err)
	} else if ok {
		rows, err := s.DB.QueryContext(ctx, `SELECT id, device_login_confirmation FROM principal`)
		if err != nil {
			return fmt.Errorf("carry over device_login_confirmation: %w", err)
		}
		var on []string
		for rows.Next() {
			var id string
			var v bool
			if err := rows.Scan(&id, &v); err != nil {
				_ = rows.Close()
				return fmt.Errorf("carry over device_login_confirmation: %w", err)
			}
			if v {
				on = append(on, id)
			}
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, id := range on {
			if err := put(settingConfirmation, settingProviderUser, id, "true"); err != nil {
				return fmt.Errorf("carry over device_login_confirmation of %s: %w", id, err)
			}
		}
	}
	return nil
}

func (s *Store) queryPairs(ctx context.Context, query string) ([][2]string, error) {
	rows, err := s.DB.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	var out [][2]string
	for rows.Next() {
		var a, b string
		if err := rows.Scan(&a, &b); err != nil {
			_ = rows.Close()
			return nil, err
		}
		out = append(out, [2]string{a, b})
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return out, rows.Err()
}

// rebind writes ? placeholders the way the dialect wants them.
func (s *Store) rebind(query string) string {
	if s.dialect != dialect.Postgres {
		return query
	}
	out := make([]byte, 0, len(query)+8)
	n := 0
	for i := 0; i < len(query); i++ {
		if query[i] == '?' {
			n++
			out = append(out, fmt.Sprintf("$%d", n)...)
			continue
		}
		out = append(out, query[i])
	}
	return string(out)
}

// quote quotes an identifier that is a reserved word somewhere.
func (s *Store) quote(name string) string {
	if s.dialect == dialect.MySQL {
		return "`" + name + "`"
	}
	return `"` + name + `"`
}

// columnExists reports whether a table has a column, on any dialect.
func (s *Store) columnExists(ctx context.Context, table, column string) (bool, error) {
	var n int
	var err error
	switch s.dialect {
	case dialect.Postgres:
		err = s.DB.QueryRowContext(ctx, `SELECT count(*) FROM information_schema.columns
			WHERE table_schema = current_schema() AND table_name = $1 AND column_name = $2`, table, column).Scan(&n)
	case dialect.MySQL:
		err = s.DB.QueryRowContext(ctx, `SELECT count(*) FROM information_schema.columns
			WHERE table_schema = DATABASE() AND table_name = ? AND column_name = ?`, table, column).Scan(&n)
	default:
		err = s.DB.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info(?) WHERE name = ?`, table, column).Scan(&n)
	}
	if err != nil {
		return false, fmt.Errorf("inspect %s: %w", table, err)
	}
	return n > 0, nil
}

// LegacyOIDCProvider is one row of the oidc_provider table versions before 17
// kept the console's sign-in providers in. Its client secret is still sealed
// with the oidc_client_key secret and the provider id.
type LegacyOIDCProvider struct {
	ID, DisplayName, Issuer, ClientID string
	ClientSecretSealed                []byte
	Enabled                           bool
	Scopes, CAPEM                     string
	InsecureSkipVerify                bool
	GroupsClaim, AllowedGroups        string
	AdminGroups, Registration         string
	CreatedAt, UpdatedAt              string
}

// LegacyOIDCProviders reads what is left of the oidc_provider table, oldest
// first; nil when the table is gone. The start-up moves each row into the
// setting system and then drops the table (DropLegacyOIDCProviders).
func (s *Store) LegacyOIDCProviders(ctx context.Context) ([]LegacyOIDCProvider, error) {
	ok, err := s.tableExists(ctx, "oidc_provider")
	if err != nil || !ok {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT id, display_name, issuer, client_id, client_secret_enc, enabled,
		scopes, ca_pem, insecure_skip_verify, groups_claim, allowed_groups, admin_groups, registration,
		created_at, updated_at FROM oidc_provider ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("read oidc_provider: %w", err)
	}
	var out []LegacyOIDCProvider
	for rows.Next() {
		var p LegacyOIDCProvider
		if err := rows.Scan(&p.ID, &p.DisplayName, &p.Issuer, &p.ClientID, &p.ClientSecretSealed, &p.Enabled,
			&p.Scopes, &p.CAPEM, &p.InsecureSkipVerify, &p.GroupsClaim, &p.AllowedGroups, &p.AdminGroups,
			&p.Registration, &p.CreatedAt, &p.UpdatedAt); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("read oidc_provider: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if out == nil {
		out = []LegacyOIDCProvider{}
	}
	return out, rows.Err()
}

// LegacyOIDCClientKey is the key the old table sealed client secrets with, or
// nil when there is none.
func (s *Store) LegacyOIDCClientKey(ctx context.Context) ([]byte, error) {
	v, err := s.secretValue(ctx, SecretOIDCClientKey)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return v, err
}

// DropLegacyOIDCProviders drops the emptied oidc_provider table and the key its
// secrets were sealed with.
func (s *Store) DropLegacyOIDCProviders(ctx context.Context) error {
	if _, err := s.DB.ExecContext(ctx, `DROP TABLE IF EXISTS oidc_provider`); err != nil {
		return fmt.Errorf("drop oidc_provider: %w", err)
	}
	if _, err := s.Ent.ServerSecret.Delete().Where(serversecret.IDEQ(SecretOIDCClientKey)).Exec(ctx); err != nil {
		return fmt.Errorf("delete %s: %w", SecretOIDCClientKey, err)
	}
	return nil
}
