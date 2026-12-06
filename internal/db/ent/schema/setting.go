package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// SettingValue is one stored setting value (DESIGN.qalum-settings.md),
// ABP's Setting entity: a value of the setting `name` under one provider.
// The global provider's key is ""; the user provider's is a principal ID.
// A list item's fields are flat keys with the item's index as a path segment
// (domains.3.host), the CFG-006 namespace the configuration file uses too.
//
// Only the providers that can be written live here: the built-in default is a
// definition's and the configuration is the deployment's. Who changed a value
// and when is in the audit trail, not on the row, as with permission_grant.
type SettingValue struct{ ent.Schema }

func (SettingValue) Annotations() []schema.Annotation { return table("setting_value") }
func (SettingValue) Fields() []ent.Field {
	return []ent.Field{
		field.String("name"),
		field.String("provider"),
		field.String("provider_key").Default(""),
		longText("value"),
	}
}
func (SettingValue) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("name", "provider", "provider_key").Unique().StorageKey("uq_setting_value"),
		// A principal's values, or every global value, are read together.
		index.Fields("provider", "provider_key").StorageKey("idx_setting_value_key"),
	}
}
