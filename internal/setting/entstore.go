package setting

import (
	"context"
	"fmt"

	"github.com/developers-homelab/qalum/internal/db/ent"
	"github.com/developers-homelab/qalum/internal/db/ent/settingvalue"
)

// EntStore is the setting_value table (DESIGN.qalum-settings.md), on any of
// the three databases the server supports.
type EntStore struct{ c *ent.Client }

// NewEntStore wraps c.
func NewEntStore(c *ent.Client) *EntStore { return &EntStore{c: c} }

// Values reads every value under one provider key.
func (s *EntStore) Values(ctx context.Context, provider, key string) (map[string]string, error) {
	rows, err := s.c.SettingValue.Query().
		Where(settingvalue.Provider(provider), settingvalue.ProviderKey(key)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(rows))
	for _, r := range rows {
		out[r.Name] = r.Value
	}
	return out, nil
}

// ValuesOf reads one setting's value under every key of a provider.
func (s *EntStore) ValuesOf(ctx context.Context, name, provider string) (map[string]string, error) {
	rows, err := s.c.SettingValue.Query().
		Where(settingvalue.Name(name), settingvalue.Provider(provider)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(rows))
	for _, r := range rows {
		out[r.ProviderKey] = r.Value
	}
	return out, nil
}

// Apply sets and clears values under one provider key in one transaction.
func (s *EntStore) Apply(ctx context.Context, provider, key string, set map[string]string, clear []string) error {
	tx, err := s.c.Tx(ctx)
	if err != nil {
		return err
	}
	if len(clear) > 0 {
		if _, err := tx.SettingValue.Delete().Where(
			settingvalue.Provider(provider), settingvalue.ProviderKey(key), settingvalue.NameIn(clear...),
		).Exec(ctx); err != nil {
			return rollback(tx, err)
		}
	}
	for name, value := range set {
		err := tx.SettingValue.Create().
			SetName(name).SetProvider(provider).SetProviderKey(key).SetValue(value).
			OnConflictColumns(settingvalue.FieldName, settingvalue.FieldProvider, settingvalue.FieldProviderKey).
			UpdateValue().
			Exec(ctx)
		if err != nil {
			return rollback(tx, err)
		}
	}
	return tx.Commit()
}

// DeleteKey removes every value under one provider key: a deleted account's
// own settings go with it.
func (s *EntStore) DeleteKey(ctx context.Context, provider, key string) error {
	_, err := s.c.SettingValue.Delete().
		Where(settingvalue.Provider(provider), settingvalue.ProviderKey(key)).
		Exec(ctx)
	return err
}

func rollback(tx *ent.Tx, err error) error {
	if rerr := tx.Rollback(); rerr != nil {
		return fmt.Errorf("%w (rollback: %v)", err, rerr)
	}
	return err
}
