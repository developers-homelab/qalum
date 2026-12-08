-- +goose Up
CREATE TABLE IF NOT EXISTS `qalum_role_grant_sources` (
  `tenant_id` TEXT NOT NULL,
  `principal_id` TEXT NOT NULL,
  `role_id` TEXT NOT NULL,
  `source` TEXT NOT NULL CHECK (`source` IN ('manual', 'claim', 'seed')),
  `updated_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `principal_id`, `role_id`)
);

CREATE TABLE IF NOT EXISTS `qalum_oidc_provider_meta` (
  `tenant_id` TEXT NOT NULL,
  `provider_id` TEXT NOT NULL,
  `admin_groups_json` TEXT NOT NULL DEFAULT '[]',
  `labels_json` TEXT NOT NULL DEFAULT '{}',
  `updated_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `provider_id`)
);

-- +goose Down
SELECT 1;
