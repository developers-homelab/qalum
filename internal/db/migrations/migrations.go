// Package migrations contains the versioned SQL migrations applied at
// startup. Each migration is append-only; never edit a released migration.
package migrations

import "github.com/developers-homelab/qalum/internal/db"

// V1 is the S0 baseline: schema_meta plus the principal/credential/session
// skeletons the Identity design (§2) and Audit (§13) require. Concrete
// columns expand in later milestones; the scaffolding establishes the no
// cascading FK discipline (ID-016) from day one.
func V1() db.Migration {
	return db.Migration{
		Version: 1,
		Statements: []string{
			`CREATE TABLE IF NOT EXISTS principal (
    id           TEXT PRIMARY KEY,
    issuer       TEXT NOT NULL,
    subject      TEXT NOT NULL,
    display_name TEXT NOT NULL DEFAULT '',
    email        TEXT NOT NULL DEFAULT '',
    email_verified INTEGER NOT NULL DEFAULT 0,
    status       TEXT NOT NULL DEFAULT 'active',
    is_admin     INTEGER NOT NULL DEFAULT 0,
    created_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    UNIQUE (issuer, subject)
);`,
			`CREATE TABLE IF NOT EXISTS credential (
    id            TEXT PRIMARY KEY,
    principal_id  TEXT NOT NULL,
    secret_hash   TEXT NOT NULL,
    label         TEXT NOT NULL DEFAULT '',
    created_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    last_used_at  TEXT,
    revoked_at    TEXT,
    FOREIGN KEY (principal_id) REFERENCES principal(id)
    -- Note: session/audit tables do NOT cascade to principal (ID-016).
    -- They reference principal_id as a plain text column with no FK, or a
    -- FK with ON DELETE NO ACTION, established in I1/I3.
);`,
			`CREATE TABLE IF NOT EXISTS session (
    id                       TEXT PRIMARY KEY,
    -- principal_id intentionally has NO foreign key to principal (ID-016).
    -- Deleting a principal must not destroy the audit trail.
    principal_id             TEXT NOT NULL,
    principal_label_snapshot TEXT NOT NULL DEFAULT '',
    credential_id           TEXT,
    requested_prefix         TEXT NOT NULL DEFAULT '',
    allocated_prefix         TEXT NOT NULL DEFAULT '',
    started_at               TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    ended_at                 TEXT,
    end_reason               TEXT,
    client_address           TEXT,
    client_address_trusted   INTEGER NOT NULL DEFAULT 0,
    bytes_in                 INTEGER NOT NULL DEFAULT 0,
    bytes_out                INTEGER NOT NULL DEFAULT 0,
    request_count            INTEGER NOT NULL DEFAULT 0
);`,
			`CREATE TABLE IF NOT EXISTS audit_event (
    id             TEXT PRIMARY KEY,
    occurred_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    -- principal_id / credential_id nullable for failed auth (no principal yet).
    principal_id   TEXT,
    credential_id  TEXT,
    event_type     TEXT NOT NULL,
    detail         TEXT NOT NULL DEFAULT '{}',
    prev_hash      TEXT,
    hash           TEXT NOT NULL
    -- append-only through every interface (AUD-010, ID-018). No UPDATE/DELETE
    -- outside the retention job.
);`,
			// AUD-010 is a property of the store, not of the code that happens
			// to be in front of it. Enforced here, anything holding the
			// database handle -- a future query path, an operator with the
			// sqlite3 shell -- meets the same refusal.
			//
			// The AUD-013 retention job is the one sanctioned deletion path.
			// It must DROP the delete trigger, remove the expired rows, and
			// recreate it inside a single transaction, so the window in which
			// history can be rewritten is a named piece of code rather than an
			// ambient capability.
			`CREATE TRIGGER IF NOT EXISTS audit_event_no_update
 BEFORE UPDATE ON audit_event
 BEGIN SELECT RAISE(ABORT, 'audit_event is append-only (AUD-010)'); END;`,
			`CREATE TRIGGER IF NOT EXISTS audit_event_no_delete
 BEFORE DELETE ON audit_event
 BEGIN SELECT RAISE(ABORT, 'audit_event is append-only (AUD-010)'); END;`,
			`CREATE INDEX IF NOT EXISTS idx_principal_is ON principal(issuer, subject);`,
			`CREATE INDEX IF NOT EXISTS idx_session_principal ON session(principal_id);`,
			`CREATE INDEX IF NOT EXISTS idx_audit_occurred ON audit_event(occurred_at);`,
		},
	}
}

// All returns the ordered migrations for the embedded schema.
// V2 is the v0.2 console baseline (CN-030..CN-032): browser sessions and their
// rotating refresh tokens, the persisted secret store, and the indexes the
// console list endpoints need.
//
// The console session is a separate thing from a `pth_` credential by design
// (CN-002): one authenticates a browser tab for minutes, the other authorises a
// tunnel for days, and neither may stand in for the other.
func V2() db.Migration {
	return db.Migration{
		Version: 2,
		Statements: []string{
			// CN-030: principal_id carries no foreign key, for the reason
			// ID-016 gives about session and audit rows -- deleting a principal
			// must not cascade into the records of what happened.
			`CREATE TABLE IF NOT EXISTS console_session (
    id                     TEXT PRIMARY KEY,
    principal_id           TEXT NOT NULL,
    created_at             TEXT NOT NULL,
    last_seen_at           TEXT NOT NULL,
    expires_at             TEXT NOT NULL,
    revoked_at             TEXT,
    revoke_reason          TEXT NOT NULL DEFAULT '',
    user_agent             TEXT NOT NULL DEFAULT '',
    client_address         TEXT NOT NULL DEFAULT '',
    client_address_trusted INTEGER NOT NULL DEFAULT 0
);`,
			// The refresh chain is per session, so reuse detection (CN-014) can
			// walk it: a presented token whose row already has used_at set is a
			// replay, and the whole family goes.
			//
			// token_hash is UNIQUE and never the token itself (CN-013), the
			// same discipline ID-031 applies to credential secrets.
			`CREATE TABLE IF NOT EXISTS console_refresh (
    id          TEXT PRIMARY KEY,
    session_id  TEXT NOT NULL,
    token_hash  TEXT NOT NULL UNIQUE,
    issued_at   TEXT NOT NULL,
    used_at     TEXT,
    replaced_by TEXT,
    revoked_at  TEXT,
    FOREIGN KEY (session_id) REFERENCES console_session(id)
);`,
			// CN-017/CN-031: a signing key that does not survive a restart logs
			// everyone out on each deploy, and makes "my session died" look
			// exactly like a real revocation.
			`CREATE TABLE IF NOT EXISTS server_secret (
    name       TEXT PRIMARY KEY,
    value      BLOB NOT NULL,
    created_at TEXT NOT NULL
);`,
			`CREATE INDEX IF NOT EXISTS idx_console_session_principal ON console_session(principal_id);`,
			`CREATE INDEX IF NOT EXISTS idx_console_refresh_session ON console_refresh(session_id);`,
			// CN-032: the console lists sessions by state and by time, and
			// users by status. Without these the list endpoints table-scan a
			// table that grows one row per tunnel.
			`CREATE INDEX IF NOT EXISTS idx_session_ended ON session(ended_at);`,
			`CREATE INDEX IF NOT EXISTS idx_session_started ON session(started_at);`,
			`CREATE INDEX IF NOT EXISTS idx_principal_status ON principal(status);`,
			`CREATE INDEX IF NOT EXISTS idx_credential_principal ON credential(principal_id);`,
		},
	}
}

// V3 is the v0.2 authentication baseline (AUTH-001..AUTH-100). It adds the
// role/permission tables, the two tunnel credentials that replace the single
// `credential` row (device key and API key), external identities as rows of
// their own, and the pending device-key registrations the login flow polls.
//
// It is an expand migration: nothing is dropped that code still reads. The
// legacy principal columns (issuer, subject, is_admin) stay until the code has
// moved off them; only their UNIQUE constraint goes, because AUTH-041 lets one
// user hold several external identities and a uniqueness rule on the principal
// row cannot express that.
//
// The one thing it does remove is credential's foreign key to principal
// (AUTH-063). That key is why deleting a user answered 500: a credential is
// revoked and not deleted, so its row outlives the principal, and
// `DELETE FROM principal` therefore always violated the constraint -- after
// the tunnels had already been closed, leaving the account behind with no way
// to retry successfully.
func V3() db.Migration {
	return db.Migration{
		Version: 3,
		Statements: []string{
			// --- credential: same shape, no foreign key (AUTH-063) ---
			`CREATE TABLE credential_v3 (
    id            TEXT PRIMARY KEY,
    principal_id  TEXT NOT NULL,
    secret_hash   TEXT NOT NULL,
    label         TEXT NOT NULL DEFAULT '',
    created_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    last_used_at  TEXT,
    revoked_at    TEXT
);`,
			`INSERT INTO credential_v3(id, principal_id, secret_hash, label, created_at, last_used_at, revoked_at)
 SELECT id, principal_id, secret_hash, label, created_at, last_used_at, revoked_at FROM credential;`,
			`DROP TABLE credential;`,
			`ALTER TABLE credential_v3 RENAME TO credential;`,
			`CREATE INDEX IF NOT EXISTS idx_credential_principal ON credential(principal_id);`,

			// --- principal: drop UNIQUE (issuer, subject) (AUTH-041) ---
			// Rebuilt after credential so that nothing references it while it
			// is dropped; with foreign_keys on, an inbound key would turn the
			// DROP into a constraint violation.
			`CREATE TABLE principal_v3 (
    id             TEXT PRIMARY KEY,
    issuer         TEXT NOT NULL DEFAULT '',
    subject        TEXT NOT NULL DEFAULT '',
    display_name   TEXT NOT NULL DEFAULT '',
    email          TEXT NOT NULL DEFAULT '',
    email_verified INTEGER NOT NULL DEFAULT 0,
    status         TEXT NOT NULL DEFAULT 'active',
    is_admin       INTEGER NOT NULL DEFAULT 0,
    created_at     TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
);`,
			`INSERT INTO principal_v3(id, issuer, subject, display_name, email, email_verified, status, is_admin, created_at)
 SELECT id, issuer, subject, display_name, email, email_verified, status, is_admin, created_at FROM principal;`,
			`DROP TABLE principal;`,
			`ALTER TABLE principal_v3 RENAME TO principal;`,
			`CREATE INDEX IF NOT EXISTS idx_principal_status ON principal(status);`,
			// Partial: rows carrying a legacy (issuer, subject) keep their old
			// guarantee; rows created under the new model leave both empty and
			// are keyed through external_identity instead.
			`CREATE UNIQUE INDEX IF NOT EXISTS idx_principal_is ON principal(issuer, subject) WHERE issuer <> '';`,

			// --- roles and permissions (AUTH-070..AUTH-074) ---
			`CREATE TABLE IF NOT EXISTS role (
    name        TEXT PRIMARY KEY,
    description TEXT NOT NULL DEFAULT '',
    builtin     INTEGER NOT NULL DEFAULT 0
);`,
			`CREATE TABLE IF NOT EXISTS permission (
    name        TEXT PRIMARY KEY,
    description TEXT NOT NULL DEFAULT ''
);`,
			`CREATE TABLE IF NOT EXISTS role_permission (
    role_name       TEXT NOT NULL,
    permission_name TEXT NOT NULL,
    PRIMARY KEY (role_name, permission_name),
    FOREIGN KEY (role_name) REFERENCES role(name) ON DELETE CASCADE,
    FOREIGN KEY (permission_name) REFERENCES permission(name) ON DELETE CASCADE
);`,
			// principal_id carries no foreign key, the discipline ID-016 sets
			// for every table that references a principal. Grants are removed
			// explicitly in the delete transaction (ID-052), not by a cascade
			// nobody can see.
			`CREATE TABLE IF NOT EXISTS principal_role (
    principal_id TEXT NOT NULL,
    role_name    TEXT NOT NULL,
    granted_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    granted_by   TEXT,
    PRIMARY KEY (principal_id, role_name),
    FOREIGN KEY (role_name) REFERENCES role(name) ON DELETE CASCADE
);`,

			// --- external identities (ID-010, AUTH-041) ---
			`CREATE TABLE IF NOT EXISTS external_identity (
    id             TEXT PRIMARY KEY,
    principal_id   TEXT NOT NULL,
    issuer         TEXT NOT NULL,
    subject        TEXT NOT NULL,
    email          TEXT NOT NULL DEFAULT '',
    email_verified INTEGER NOT NULL DEFAULT 0,
    created_at     TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    UNIQUE (issuer, subject)
);`,
			`CREATE INDEX IF NOT EXISTS idx_external_identity_principal ON external_identity(principal_id);`,

			// --- device keys (AUTH-002, AUTH-003, AUTH-015) ---
			// public_key is the whole record: the server holds no secret that
			// could be replayed if this table leaked.
			`CREATE TABLE IF NOT EXISTS device_key (
    id            TEXT PRIMARY KEY,
    principal_id  TEXT NOT NULL,
    public_key    BLOB NOT NULL,
    hostname      TEXT NOT NULL DEFAULT '',
    label         TEXT NOT NULL DEFAULT '',
    created_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    last_used_at  TEXT,
    revoked_at    TEXT,
    revoke_reason TEXT NOT NULL DEFAULT ''
);`,
			`CREATE UNIQUE INDEX IF NOT EXISTS idx_device_key_public ON device_key(public_key);`,
			`CREATE INDEX IF NOT EXISTS idx_device_key_principal ON device_key(principal_id);`,

			// --- API keys (AUTH-004, AUTH-005, ID-031) ---
			`CREATE TABLE IF NOT EXISTS api_key (
    id            TEXT PRIMARY KEY,
    principal_id  TEXT NOT NULL,
    secret_hash   TEXT NOT NULL UNIQUE,
    label         TEXT NOT NULL DEFAULT '',
    created_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    last_used_at  TEXT,
    revoked_at    TEXT,
    revoke_reason TEXT NOT NULL DEFAULT ''
);`,
			`CREATE INDEX IF NOT EXISTS idx_api_key_principal ON api_key(principal_id);`,

			// --- pending device-key registrations (AUTH-011, AUTH-023) ---
			// The handle is what the CLI polls (AUTH-013); there is no user
			// code, because there is no page to type one into (AUTH-010).
			`CREATE TABLE IF NOT EXISTS device_registration (
    handle        TEXT PRIMARY KEY,
    public_key    BLOB NOT NULL,
    hostname      TEXT NOT NULL DEFAULT '',
    label         TEXT NOT NULL DEFAULT '',
    created_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    expires_at    TEXT NOT NULL,
    status        TEXT NOT NULL DEFAULT 'pending',
    decided_at    TEXT,
    decided_by    TEXT,
    device_key_id TEXT
);`,
			`CREATE INDEX IF NOT EXISTS idx_device_registration_status ON device_registration(status, expires_at);`,

			// --- local passwords (AUTH-041, ID-020..ID-022) ---
			// The table was previously created on the fly by NewPasswordStore,
			// outside the versioned path ID-019 requires. It is declared here
			// so a fresh database and an upgraded one agree.
			`CREATE TABLE IF NOT EXISTS auth_password (
    principal_id TEXT PRIMARY KEY,
    hash TEXT NOT NULL,
    salt BLOB NOT NULL
);`,
			`ALTER TABLE auth_password ADD COLUMN username TEXT NOT NULL DEFAULT '';`,
			`ALTER TABLE auth_password ADD COLUMN updated_at TEXT NOT NULL DEFAULT '';`,

			// --- seed the shipped permissions and roles (AUTH-071, AUTH-074) ---
			`INSERT OR IGNORE INTO role(name, description, builtin) VALUES
 ('admin','Full administration of users, credentials, tunnels and audit',1),
 ('user','Manages only its own credentials and tunnels',1);`,
			`INSERT OR IGNORE INTO permission(name, description) VALUES
 ('devicekeys:read','List own device keys'),
 ('devicekeys:revoke','Revoke own device keys'),
 ('apikeys:create','Create own API keys'),
 ('apikeys:read','List own API keys'),
 ('apikeys:revoke','Revoke own API keys'),
 ('tunnels:read','List own tunnels'),
 ('tunnels:close','Close own tunnels'),
 ('identities:bind','Bind own external identities'),
 ('devicekeys:read.any','List anyone''s device keys'),
 ('devicekeys:revoke.any','Revoke anyone''s device keys'),
 ('apikeys:read.any','List anyone''s API keys'),
 ('apikeys:revoke.any','Revoke anyone''s API keys'),
 ('tunnels:read.any','List anyone''s tunnels'),
 ('tunnels:close.any','Close anyone''s tunnels'),
 ('users:create','Create users'),
 ('users:read','View users'),
 ('users:write','Modify users'),
 ('users:suspend','Suspend and resume users'),
 ('users:delete','Delete users'),
 ('users:approve','Approve or reject pending registrations'),
 ('roles:assign','Grant and revoke roles'),
 ('audit:read','Read the audit trail'),
 ('audit:export','Export the audit trail'),
 ('settings:write','Change server settings');`,
			`INSERT OR IGNORE INTO role_permission(role_name, permission_name)
 SELECT 'admin', name FROM permission;`,
			`INSERT OR IGNORE INTO role_permission(role_name, permission_name) VALUES
 ('user','devicekeys:read'),
 ('user','devicekeys:revoke'),
 ('user','apikeys:create'),
 ('user','apikeys:read'),
 ('user','apikeys:revoke'),
 ('user','tunnels:read'),
 ('user','tunnels:close'),
 ('user','identities:bind');`,

			// --- carry the existing rows into the new model ---
			`INSERT OR IGNORE INTO principal_role(principal_id, role_name) SELECT id, 'user' FROM principal;`,
			`INSERT OR IGNORE INTO principal_role(principal_id, role_name) SELECT id, 'admin' FROM principal WHERE is_admin = 1;`,
			`INSERT OR IGNORE INTO external_identity(id, principal_id, issuer, subject, email, email_verified, created_at)
 SELECT lower(hex(randomblob(16))), id, issuer, subject, email, email_verified, created_at
 FROM principal WHERE issuer <> '' AND issuer <> 'local';`,
			`UPDATE auth_password SET username = (
   SELECT p.subject FROM principal p WHERE p.id = auth_password.principal_id AND p.issuer = 'local'
 ) WHERE username = '' AND EXISTS (
   SELECT 1 FROM principal p WHERE p.id = auth_password.principal_id AND p.issuer = 'local'
 );`,
			`CREATE UNIQUE INDEX IF NOT EXISTS idx_auth_password_username ON auth_password(username) WHERE username <> '';`,
		},
	}
}

// V4 adds the OIDC providers an administrator configures in the console. The
// ones from the config file or environment are not stored here: they are
// read-only by design, so a row in this table is always a console-owned one.
//
// client_secret_enc is the sealed secret (AES-256-GCM, nonce prefixed). It is
// a BLOB the API never returns; the empty value means the provider has none.
func V4() db.Migration {
	return db.Migration{
		Version: 4,
		Statements: []string{
			`CREATE TABLE IF NOT EXISTS oidc_provider (
    id                TEXT PRIMARY KEY,
    display_name      TEXT NOT NULL DEFAULT '',
    issuer            TEXT NOT NULL,
    client_id         TEXT NOT NULL,
    client_secret_enc BLOB NOT NULL DEFAULT X'',
    enabled           INTEGER NOT NULL DEFAULT 1,
    created_at        TEXT NOT NULL,
    updated_at        TEXT NOT NULL
);`,
		},
	}
}

// V5 records where a role grant came from. A grant the OIDC admin claim made
// ('claim') follows the claim and is withdrawn when the claim stops matching
// (ID-043); one an administrator or the seed made ('manual', the default) is
// never the claim's to take away.
func V5() db.Migration {
	return db.Migration{
		Version: 5,
		Statements: []string{
			`ALTER TABLE principal_role ADD COLUMN source TEXT NOT NULL DEFAULT 'manual';`,
		},
	}
}

// V6 gives a console-owned OIDC provider the three settings that were fixed
// for every provider: the scopes it asks for, a CA bundle to trust when the IdP
// is signed by a private CA, and (for a local test IdP only) a switch that
// skips certificate verification. All three default to the old behaviour.
func V6() db.Migration {
	return db.Migration{
		Version: 6,
		Statements: []string{
			`ALTER TABLE oidc_provider ADD COLUMN scopes TEXT NOT NULL DEFAULT '';`,
			`ALTER TABLE oidc_provider ADD COLUMN ca_pem TEXT NOT NULL DEFAULT '';`,
			`ALTER TABLE oidc_provider ADD COLUMN insecure_skip_verify INTEGER NOT NULL DEFAULT 0;`,
		},
	}
}

// V7 gives a console-owned OIDC provider its group settings: the claim that
// lists an account's groups, the groups allowed to sign in (none listed means
// everyone), and the groups that grant the admin role. Lists are newline
// separated, because a group name can contain spaces.
func V7() db.Migration {
	return db.Migration{
		Version: 7,
		Statements: []string{
			`ALTER TABLE oidc_provider ADD COLUMN groups_claim TEXT NOT NULL DEFAULT '';`,
			`ALTER TABLE oidc_provider ADD COLUMN allowed_groups TEXT NOT NULL DEFAULT '';`,
			`ALTER TABLE oidc_provider ADD COLUMN admin_groups TEXT NOT NULL DEFAULT '';`,
		},
	}
}

// V8 moves pending device-key registrations out of the database and records
// what the login hardening of AUTH-025..AUTH-027 needs to keep.
//
//   - device_registration is dropped. A registration lives ten minutes and is
//     written by an endpoint that takes no credential; it is login state, and
//     it now lives in the cache (memory, or Redis with cache.url), which
//     forgets it on its own. The table only ever existed in v0.2 development
//     builds; a login in progress at the upgrade has to be run again.
//   - device_key.registered_from / registered_from_trusted: the address the
//     login came from, shown to the key's owner (AUTH-027).
//   - principal.device_login_confirmation: whether this account asks for a
//     confirmation code when it approves a device key (AUTH-026). Off by
//     default, which is how every account behaved before.
//   - devicekeys:settings lets an account change that for itself.
func V8() db.Migration {
	return db.Migration{
		Version: 8,
		Statements: []string{
			`DROP INDEX IF EXISTS idx_device_registration_status;`,
			`DROP TABLE IF EXISTS device_registration;`,
			`ALTER TABLE device_key ADD COLUMN registered_from TEXT NOT NULL DEFAULT '';`,
			`ALTER TABLE device_key ADD COLUMN registered_from_trusted INTEGER NOT NULL DEFAULT 0;`,
			`ALTER TABLE principal ADD COLUMN device_login_confirmation INTEGER NOT NULL DEFAULT 0;`,
			`INSERT OR IGNORE INTO permission(name, description) VALUES
 ('devicekeys:settings','Change own device-key login settings');`,
			`INSERT OR IGNORE INTO role_permission(role_name, permission_name) VALUES
 ('admin','devicekeys:settings'),
 ('user','devicekeys:settings');`,
		},
	}
}

// V9 puts making a device key behind a permission, as making an API key
// already was. devicekeys:create covers approving a `qalum login` and
// pasting a public key in; both shipped roles get it, so every account that
// holds a role keeps doing what it did. Only an account left with no role at
// all loses it -- before, a session alone was enough to mint keys.
func V9() db.Migration {
	return db.Migration{
		Version: 9,
		Statements: []string{
			`INSERT OR IGNORE INTO permission(name, description) VALUES
 ('devicekeys:create','Approve or register own device keys');`,
			`INSERT OR IGNORE INTO role_permission(role_name, permission_name) VALUES
 ('admin','devicekeys:create'),
 ('user','devicekeys:create');`,
		},
	}
}

func All() ([]db.Migration, error) {
	schema, err := db.NewSchema(V1(), V2(), V3(), V4(), V5(), V6(), V7(), V8(), V9())
	if err != nil {
		return nil, err
	}
	vs := schema.Versions()
	out := make([]db.Migration, 0, len(vs))
	for _, v := range vs {
		m, _ := schema.Migration(v)
		out = append(out, m)
	}
	return out, nil
}

// Schema returns the embedded *db.Schema, ready for db.Open.
func Schema() (*db.Schema, error) {
	return db.NewSchema(V1(), V2(), V3(), V4(), V5(), V6(), V7(), V8(), V9())
}
