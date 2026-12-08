-- +goose Up
CREATE TABLE IF NOT EXISTS qalum_external_identities (
  tenant_id TEXT NOT NULL,
  issuer_url TEXT NOT NULL,
  external_subject TEXT NOT NULL,
  provider_id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  email TEXT NOT NULL DEFAULT '',
  email_verified BOOLEAN NOT NULL DEFAULT FALSE,
  linked_at TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (tenant_id, issuer_url, external_subject)
);

CREATE INDEX IF NOT EXISTS idx_qalum_ext_id_account
  ON qalum_external_identities (tenant_id, account_id);

ALTER TABLE qalum_external_identities ENABLE ROW LEVEL SECURITY;
ALTER TABLE qalum_external_identities FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS qalum_external_identities_tenant_isolation ON qalum_external_identities;
CREATE POLICY qalum_external_identities_tenant_isolation ON qalum_external_identities
  USING (tenant_id = current_setting('pangolin.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('pangolin.tenant_id', true));

-- +goose Down
SELECT 1;
