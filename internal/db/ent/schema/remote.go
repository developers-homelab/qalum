package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// The tables Qalum Remote adds (DESIGN.qalum-remote.md). Like every
// other table here, none has a foreign key onto principal: a pairing is
// removed explicitly with the account (RM-071), not by a cascade.

// RemoteDevice is one Remote pairing (RM-010): the Remote public key a device
// key registered, and whether its owner confirmed it.
//
// There is one row per device key. Pairing the same device key again replaces
// the Remote key on the same row and raises pairing_version, so the device id
// stays the machine's and a command signed for the old pairing names a
// version the device no longer holds (RM-041).
type RemoteDevice struct{ ent.Schema }

func (RemoteDevice) Annotations() []schema.Annotation { return table("remote_device") }
func (RemoteDevice) Fields() []ent.Field {
	return []ent.Field{
		stringID("id"),
		field.String("principal_id"),
		// device_key_id is the original device key (AUTH-001) that started the
		// pairing; revoking it ends the pairing (RM-013).
		field.String("device_key_id"),
		field.Bytes("remote_public_key"),
		longText("hostname"),
		// status is pending, active or revoked. "expired" is never stored: a
		// pending row past code_expires_at or out of attempts reads as it.
		field.String("status").Default("pending"),
		field.Int("pairing_version").Default(1),
		// code_hash is the hex SHA-256 of the normalised pairing code; the
		// code itself is never stored. Empty once the pairing is confirmed.
		field.String("code_hash").Default(""),
		field.String("code_expires_at").Default(""),
		field.Int("failed_attempts").Default(0),
		field.String("created_at").DefaultFunc(Now),
		field.String("confirmed_at").Optional().Nillable(),
		field.String("last_seen_at").Optional().Nillable(),
		field.String("revoked_at").Optional().Nillable(),
		longText("revoke_reason"),
	}
}
func (RemoteDevice) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("device_key_id").Unique().StorageKey("idx_remote_device_key"),
		index.Fields("principal_id").StorageKey("idx_remote_device_principal"),
	}
}
