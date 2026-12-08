-- +goose Up
CREATE TABLE IF NOT EXISTS `qalum_external_identities` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `issuer_url` VARCHAR(255) NOT NULL,
  `external_subject` VARCHAR(255) NOT NULL,
  `provider_id` VARCHAR(128) NOT NULL,
  `account_id` VARCHAR(128) NOT NULL,
  `email` VARCHAR(255) NOT NULL DEFAULT '',
  `email_verified` TINYINT(1) NOT NULL DEFAULT 0,
  `linked_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `issuer_url`, `external_subject`),
  KEY `idx_qalum_ext_id_account` (`tenant_id`, `account_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- +goose Down
SELECT 1;
