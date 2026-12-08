-- +goose Up
CREATE TABLE IF NOT EXISTS `qalum_role_grant_sources` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `principal_id` VARCHAR(128) NOT NULL,
  `role_id` VARCHAR(128) NOT NULL,
  `source` VARCHAR(16) NOT NULL CHECK (`source` IN ('manual', 'claim', 'seed')),
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `principal_id`, `role_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `qalum_oidc_provider_meta` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `provider_id` VARCHAR(128) NOT NULL,
  `admin_groups_json` MEDIUMTEXT NOT NULL,
  `labels_json` MEDIUMTEXT NOT NULL,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `provider_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- +goose Down
SELECT 1;
