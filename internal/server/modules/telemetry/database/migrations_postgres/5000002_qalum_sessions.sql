-- +goose Up
CREATE TABLE IF NOT EXISTS qalum_sessions (
  tenant_id TEXT NOT NULL,
  id TEXT NOT NULL,
  principal_id TEXT NOT NULL,
  principal_label_snapshot TEXT NOT NULL,
  credential_id TEXT NOT NULL DEFAULT '',
  requested_prefix TEXT NOT NULL DEFAULT '',
  allocated_prefix TEXT NOT NULL,
  started_at TIMESTAMPTZ NOT NULL,
  ended_at TIMESTAMPTZ NULL,
  end_reason TEXT NOT NULL DEFAULT '',
  client_address TEXT NOT NULL DEFAULT '',
  client_address_trusted BOOLEAN NOT NULL DEFAULT FALSE,
  bytes_in BIGINT NOT NULL DEFAULT 0,
  bytes_out BIGINT NOT NULL DEFAULT 0,
  request_count BIGINT NOT NULL DEFAULT 0,
  PRIMARY KEY (tenant_id, id)
);

CREATE INDEX IF NOT EXISTS idx_qalum_sessions_started
  ON qalum_sessions (tenant_id, started_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_qalum_sessions_principal
  ON qalum_sessions (tenant_id, principal_id, started_at DESC, id DESC);

ALTER TABLE qalum_sessions ENABLE ROW LEVEL SECURITY;
ALTER TABLE qalum_sessions FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS qalum_sessions_tenant_isolation ON qalum_sessions;
CREATE POLICY qalum_sessions_tenant_isolation ON qalum_sessions
  USING (tenant_id = current_setting('pangolin.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('pangolin.tenant_id', true));

-- +goose Down
SELECT 1;
