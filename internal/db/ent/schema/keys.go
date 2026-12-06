package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// The two tunnel credentials of AUTH-001. Neither has a foreign key onto
// principal (AUTH-063): a credential is revoked rather than deleted, so its row
// outlives the account.

// DeviceKey is a registered device public key. public_key is the whole
// record: the server holds no secret that could be replayed if this leaked.
type DeviceKey struct{ ent.Schema }

func (DeviceKey) Annotations() []schema.Annotation { return table("device_key") }
func (DeviceKey) Fields() []ent.Field {
	return []ent.Field{
		stringID("id"),
		field.String("principal_id"),
		field.Bytes("public_key").SchemaType(map[string]string{dialect.MySQL: "varbinary(64)"}), // ed25519: 32 bytes; MySQL cannot key a BLOB
		longText("hostname"),
		longText("label"),
		field.String("created_at").DefaultFunc(Now),
		field.String("last_used_at").Optional().Nillable(),
		field.String("revoked_at").Optional().Nillable(),
		longText("revoke_reason"),
		longText("registered_from"),
		field.Bool("registered_from_trusted").Default(false),
	}
}
func (DeviceKey) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("public_key").Unique().StorageKey("idx_device_key_public"),
		index.Fields("principal_id").StorageKey("idx_device_key_principal"),
	}
}

// APIKey is a tunnel API key; only its hash is stored.
type APIKey struct{ ent.Schema }

func (APIKey) Annotations() []schema.Annotation { return table("api_key") }
func (APIKey) Fields() []ent.Field {
	return []ent.Field{
		stringID("id"),
		field.String("principal_id"),
		field.String("secret_hash").Unique(),
		longText("label"),
		field.String("created_at").DefaultFunc(Now),
		field.String("last_used_at").Optional().Nillable(),
		field.String("revoked_at").Optional().Nillable(),
		longText("revoke_reason"),
	}
}
func (APIKey) Indexes() []ent.Index {
	return []ent.Index{index.Fields("principal_id").StorageKey("idx_api_key_principal")}
}
