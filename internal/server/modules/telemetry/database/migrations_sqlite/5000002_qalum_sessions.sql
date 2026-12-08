-- +goose Up
CREATE TABLE IF NOT EXISTS qalum_sessions (
  tenant_id TEXT NOT NULL,
  id TEXT NOT NULL,
  principal_id TEXT NOT NULL,
  principal_label_snapshot TEXT NOT NULL,
  credential_id TEXT NOT NULL DEFAULT '',
  requested_prefix TEXT NOT NULL DEFAULT '',
  allocated_prefix TEXT NOT NULL,
  started_at TEXT NOT NULL,
  ended_at TEXT NULL,
  end_reason TEXT NOT NULL DEFAULT '',
  client_address TEXT NOT NULL DEFAULT '',
  client_address_trusted INTEGER NOT NULL DEFAULT 0,
  bytes_in INTEGER NOT NULL DEFAULT 0,
  bytes_out INTEGER NOT NULL DEFAULT 0,
  request_count INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (tenant_id, id)
);

CREATE INDEX IF NOT EXISTS idx_qalum_sessions_started
  ON qalum_sessions (tenant_id, started_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_qalum_sessions_principal
  ON qalum_sessions (tenant_id, principal_id, started_at DESC, id DESC);

-- +goose Down
SELECT 1;
