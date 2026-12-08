-- +goose Up
CREATE TABLE IF NOT EXISTS qalum_remote_devices (
  tenant_id VARCHAR(64) NOT NULL,
  id VARCHAR(64) NOT NULL,
  principal_id VARCHAR(128) NOT NULL,
  device_key_id VARCHAR(128) NOT NULL,
  remote_public_key VARBINARY(64) NOT NULL,
  hostname VARCHAR(255) NOT NULL DEFAULT '',
  status VARCHAR(16) NOT NULL,
  pairing_version INT NOT NULL DEFAULT 1,
  code_digest VARBINARY(64) NULL,
  code_expires_at DATETIME(6) NOT NULL,
  failed_attempts INT NOT NULL DEFAULT 0,
  created_at DATETIME(6) NOT NULL,
  confirmed_at DATETIME(6) NULL,
  last_seen_at DATETIME(6) NULL,
  revoked_at DATETIME(6) NULL,
  revoke_reason VARCHAR(128) NOT NULL DEFAULT '',
  PRIMARY KEY (tenant_id, id),
  UNIQUE KEY uq_qalum_remote_device_key (tenant_id, device_key_id),
  INDEX idx_qalum_remote_devices_principal (tenant_id, principal_id, created_at, id),
  INDEX idx_qalum_remote_devices_created (tenant_id, created_at, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- +goose Down
SELECT 1;
