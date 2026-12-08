-- +goose Up
CREATE TABLE IF NOT EXISTS qalum_remote_devices (
  tenant_id TEXT NOT NULL,
  id TEXT NOT NULL,
  principal_id TEXT NOT NULL,
  device_key_id TEXT NOT NULL,
  remote_public_key BYTEA NOT NULL,
  hostname TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL CHECK (status IN ('pending', 'active', 'revoked')),
  pairing_version INTEGER NOT NULL DEFAULT 1,
  code_digest BYTEA NULL,
  code_expires_at TIMESTAMPTZ NOT NULL,
  failed_attempts INTEGER NOT NULL DEFAULT 0,
  created_at TIMESTAMPTZ NOT NULL,
  confirmed_at TIMESTAMPTZ NULL,
  last_seen_at TIMESTAMPTZ NULL,
  revoked_at TIMESTAMPTZ NULL,
  revoke_reason TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (tenant_id, id),
  UNIQUE (tenant_id, device_key_id)
);

CREATE INDEX IF NOT EXISTS idx_qalum_remote_devices_principal
  ON qalum_remote_devices (tenant_id, principal_id, created_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_qalum_remote_devices_created
  ON qalum_remote_devices (tenant_id, created_at DESC, id DESC);

ALTER TABLE qalum_remote_devices ENABLE ROW LEVEL SECURITY;
ALTER TABLE qalum_remote_devices FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS qalum_remote_devices_tenant_isolation ON qalum_remote_devices;
CREATE POLICY qalum_remote_devices_tenant_isolation ON qalum_remote_devices
  USING (tenant_id = current_setting('pangolin.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('pangolin.tenant_id', true));

-- +goose Down
SELECT 1;
