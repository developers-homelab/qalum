-- +goose Up
CREATE TABLE IF NOT EXISTS qalum_sessions (
  tenant_id VARCHAR(64) NOT NULL,
  id VARCHAR(64) NOT NULL,
  principal_id VARCHAR(128) NOT NULL,
  principal_label_snapshot VARCHAR(255) NOT NULL,
  credential_id VARCHAR(128) NOT NULL DEFAULT '',
  requested_prefix VARCHAR(128) NOT NULL DEFAULT '',
  allocated_prefix VARCHAR(128) NOT NULL,
  started_at DATETIME(6) NOT NULL,
  ended_at DATETIME(6) NULL,
  end_reason VARCHAR(128) NOT NULL DEFAULT '',
  client_address VARCHAR(128) NOT NULL DEFAULT '',
  client_address_trusted TINYINT(1) NOT NULL DEFAULT 0,
  bytes_in BIGINT NOT NULL DEFAULT 0,
  bytes_out BIGINT NOT NULL DEFAULT 0,
  request_count BIGINT NOT NULL DEFAULT 0,
  PRIMARY KEY (tenant_id, id),
  INDEX idx_qalum_sessions_started (tenant_id, started_at, id),
  INDEX idx_qalum_sessions_principal (tenant_id, principal_id, started_at, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- +goose Down
SELECT 1;
