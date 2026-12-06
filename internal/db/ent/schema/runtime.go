package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Session is one tunnel session.
type Session struct{ ent.Schema }

func (Session) Annotations() []schema.Annotation { return table("session") }
func (Session) Fields() []ent.Field {
	return []ent.Field{
		stringID("id"),
		field.String("principal_id"),
		longText("principal_label_snapshot"),
		field.String("credential_id").Optional().Nillable(),
		field.String("requested_prefix").Default(""),
		field.String("allocated_prefix").Default(""),
		field.String("started_at").DefaultFunc(Now),
		field.String("ended_at").Optional().Nillable(),
		field.String("end_reason").Optional().Nillable().SchemaType(longTextType),
		field.String("client_address").Optional().Nillable().SchemaType(longTextType),
		field.Bool("client_address_trusted").Default(false),
		field.Int64("bytes_in").Default(0),
		field.Int64("bytes_out").Default(0),
		field.Int64("request_count").Default(0),
	}
}
func (Session) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("principal_id").StorageKey("idx_session_principal"),
		index.Fields("ended_at").StorageKey("idx_session_ended"),
		index.Fields("started_at").StorageKey("idx_session_started"),
	}
}

// ConsoleSession is a browser session of the console (CN-030).
type ConsoleSession struct{ ent.Schema }

func (ConsoleSession) Annotations() []schema.Annotation { return table("console_session") }
func (ConsoleSession) Fields() []ent.Field {
	return []ent.Field{
		stringID("id"),
		field.String("principal_id"),
		field.String("created_at"),
		field.String("last_seen_at"),
		field.String("expires_at"),
		field.String("revoked_at").Optional().Nillable(),
		longText("revoke_reason"),
		longText("user_agent"),
		longText("client_address"),
		field.Bool("client_address_trusted").Default(false),
	}
}
func (ConsoleSession) Indexes() []ent.Index {
	return []ent.Index{index.Fields("principal_id").StorageKey("idx_console_session_principal")}
}

// ConsoleRefresh is one link of a console session's rotating refresh chain
// (CN-014). token_hash is never the token itself (CN-013).
type ConsoleRefresh struct{ ent.Schema }

func (ConsoleRefresh) Annotations() []schema.Annotation { return table("console_refresh") }
func (ConsoleRefresh) Fields() []ent.Field {
	return []ent.Field{
		stringID("id"),
		field.String("session_id"),
		field.String("token_hash").Unique(),
		field.String("issued_at"),
		field.String("used_at").Optional().Nillable(),
		field.String("replaced_by").Optional().Nillable(),
		field.String("revoked_at").Optional().Nillable(),
	}
}
func (ConsoleRefresh) Indexes() []ent.Index {
	return []ent.Index{index.Fields("session_id").StorageKey("idx_console_refresh_session")}
}

// AuditEvent is one link of the hash chain (AUD-010). seq orders the chain; it
// is unique, so two writers that read the same head cannot both append.
type AuditEvent struct{ ent.Schema }

func (AuditEvent) Annotations() []schema.Annotation { return table("audit_event") }
func (AuditEvent) Fields() []ent.Field {
	return []ent.Field{
		stringID("id"),
		field.String("occurred_at").DefaultFunc(Now),
		field.String("principal_id").Optional().Nillable(),
		field.String("credential_id").Optional().Nillable(),
		field.String("event_type"),
		field.String("detail").SchemaType(longTextType).DefaultFunc(func() string { return "{}" }),
		field.String("prev_hash").Optional().Nillable(),
		field.String("hash"),
		field.Int64("seq").Unique(),
	}
}
func (AuditEvent) Indexes() []ent.Index {
	return []ent.Index{index.Fields("occurred_at").StorageKey("idx_audit_occurred")}
}

// ServerSecret is a server-side key that must survive a restart (CN-017).
type ServerSecret struct{ ent.Schema }

func (ServerSecret) Annotations() []schema.Annotation { return table("server_secret") }
func (ServerSecret) Fields() []ent.Field {
	return []ent.Field{
		stringID("name"),
		field.Bytes("value"),
		field.String("created_at"),
	}
}

// SchemaMeta holds the schema version (ID-019) under key 'version'.
type SchemaMeta struct{ ent.Schema }

func (SchemaMeta) Annotations() []schema.Annotation { return table("schema_meta") }
func (SchemaMeta) Fields() []ent.Field {
	return []ent.Field{
		stringID("key"),
		field.Int("value"),
	}
}
