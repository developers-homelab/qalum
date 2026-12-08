-- +goose Up
CREATE TABLE IF NOT EXISTS `qalum_external_identities` (
  `tenant_id` TEXT NOT NULL,
  `issuer_url` TEXT NOT NULL,
  `external_subject` TEXT NOT NULL,
  `provider_id` TEXT NOT NULL,
  `account_id` TEXT NOT NULL,
  `email` TEXT NOT NULL DEFAULT '',
  `email_verified` INTEGER NOT NULL DEFAULT 0,
  `linked_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `issuer_url`, `external_subject`)
);

CREATE INDEX IF NOT EXISTS `idx_qalum_ext_id_account`
  ON `qalum_external_identities` (`tenant_id`, `account_id`);

-- +goose Down
SELECT 1;
