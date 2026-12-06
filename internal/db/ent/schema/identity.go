// Package schema is the code-first definition of every table Qalum owns.
// The generated client lives one directory up; run `go generate ./internal/db/ent`
// after changing anything here, and bump db.SchemaVersion (ID-019).
//
// Two conventions hold throughout:
//
//   - No edges. A principal reference is a plain string column with no foreign
//     key, the discipline ID-016 and AUTH-063 set: deleting a principal must
//     not cascade into the records of what happened, and a row that outlives
//     its principal must not turn a DELETE into a constraint error.
//   - Timestamps are RFC3339 strings written by the application, never by a
//     database default, so one definition serves SQLite, PostgreSQL and MySQL.
package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// timeFormat is the stored shape of every timestamp column: UTC, millisecond
// precision, the layout the old strftime defaults produced.
const timeFormat = "2006-01-02T15:04:05.000Z"

// Now is the default for created_at-style columns.
func Now() string { return time.Now().UTC().Format(timeFormat) }

func table(name string) []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: name}}
}

// stringID declares a text primary key stored under col.
func stringID(col string) ent.Field { return field.String("id").StorageKey(col).Immutable() }

// Principal is a user account.
type Principal struct{ ent.Schema }

func (Principal) Annotations() []schema.Annotation { return table("principal") }
func (Principal) Fields() []ent.Field {
	return []ent.Field{
		stringID("id"),
		field.String("issuer").Default(""),
		field.String("subject").Default(""),
		longText("display_name"),
		field.String("email").Default(""),
		field.Bool("email_verified").Default(false),
		field.String("status").Default("active"),
		field.Bool("is_admin").Default(false),
		field.String("created_at").DefaultFunc(Now),
	}
}
func (Principal) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("status").StorageKey("idx_principal_status"),
		// Rows carrying a legacy (issuer, subject) keep their uniqueness;
		// rows created under the external_identity model leave both empty.
		index.Fields("issuer", "subject").Unique().StorageKey("idx_principal_is").
			Annotations(entsql.IndexWhere("issuer <> ''")),
	}
}

// Role is a named role. What it may do is its grants under the role provider.
type Role struct{ ent.Schema }

func (Role) Annotations() []schema.Annotation { return table("role") }
func (Role) Fields() []ent.Field {
	return []ent.Field{
		stringID("name"),
		field.String("description").Default(""),
		field.Bool("builtin").Default(false),
	}
}

// PermissionGrant is one grant (AUTH-070): a permission given to the thing
// provider_key names under provider. The role provider's keys are role names.
// The permissions themselves are defined in code (identity.PermissionDefinitions).
type PermissionGrant struct{ ent.Schema }

func (PermissionGrant) Annotations() []schema.Annotation { return table("permission_grant") }
func (PermissionGrant) Fields() []ent.Field {
	return []ent.Field{
		field.String("permission"),
		field.String("provider"),
		field.String("provider_key"),
	}
}
func (PermissionGrant) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("permission", "provider", "provider_key").Unique().StorageKey("uq_permission_grant"),
		// Every authenticated request reads the grants of its keys.
		index.Fields("provider", "provider_key").StorageKey("idx_permission_grant_key"),
	}
}

// PrincipalRole is one role grant. source records where it came from: 'claim'
// follows an OIDC admin claim, 'manual' is never the claim's to take away.
type PrincipalRole struct{ ent.Schema }

func (PrincipalRole) Annotations() []schema.Annotation { return table("principal_role") }
func (PrincipalRole) Fields() []ent.Field {
	return []ent.Field{
		field.String("principal_id"),
		field.String("role_name"),
		field.String("granted_at").DefaultFunc(Now),
		field.String("granted_by").Optional().Nillable(),
		field.String("source").Default("manual"),
	}
}
func (PrincipalRole) Indexes() []ent.Index {
	return []ent.Index{index.Fields("principal_id", "role_name").Unique().StorageKey("uq_principal_role")}
}

// ExternalIdentity binds an (issuer, subject) pair to a principal.
type ExternalIdentity struct{ ent.Schema }

func (ExternalIdentity) Annotations() []schema.Annotation { return table("external_identity") }
func (ExternalIdentity) Fields() []ent.Field {
	return []ent.Field{
		stringID("id"),
		field.String("principal_id"),
		field.String("issuer"),
		field.String("subject"),
		field.String("email").Default(""),
		field.Bool("email_verified").Default(false),
		field.String("created_at").DefaultFunc(Now),
	}
}
func (ExternalIdentity) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("issuer", "subject").Unique().StorageKey("uq_external_identity"),
		index.Fields("principal_id").StorageKey("idx_external_identity_principal"),
	}
}

// AuthPassword is a local account's password hash.
type AuthPassword struct{ ent.Schema }

func (AuthPassword) Annotations() []schema.Annotation { return table("auth_password") }
func (AuthPassword) Fields() []ent.Field {
	return []ent.Field{
		stringID("principal_id"),
		field.String("hash"),
		field.Bytes("salt"),
		field.String("username").Default(""),
		field.String("updated_at").Default(""),
	}
}
func (AuthPassword) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("username").Unique().StorageKey("idx_auth_password_username").
			Annotations(entsql.IndexWhere("username <> ''")),
	}
}

// longTextType is the MySQL column type for free text. A bare string column is
// varchar(255) there, which refuses a user agent of 256 bytes or a CA bundle.
// SQLite and PostgreSQL have no such limit and keep their own type.
var longTextType = map[string]string{dialect.MySQL: "longtext"}

// longText is a free-text column that defaults to the empty string.
//
// The default is the application's, not the database's: MySQL refuses a literal
// DEFAULT on a TEXT column, so every dialect leaves it to the builder.
func longText(name string) ent.Field {
	return field.String(name).SchemaType(longTextType).DefaultFunc(func() string { return "" })
}
