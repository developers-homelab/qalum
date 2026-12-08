-- +goose Up
CREATE TABLE IF NOT EXISTS qalum_role_grant_sources (
  tenant_id TEXT NOT NULL,
  principal_id TEXT NOT NULL,
  role_id TEXT NOT NULL,
  source TEXT NOT NULL CHECK (source IN ('manual', 'claim', 'seed')),
  updated_at TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (tenant_id, principal_id, role_id)
);

ALTER TABLE qalum_role_grant_sources ENABLE ROW LEVEL SECURITY;
ALTER TABLE qalum_role_grant_sources FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS qalum_role_grant_sources_tenant_isolation ON qalum_role_grant_sources;
CREATE POLICY qalum_role_grant_sources_tenant_isolation ON qalum_role_grant_sources
  USING (tenant_id = current_setting('pangolin.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('pangolin.tenant_id', true));

CREATE TABLE IF NOT EXISTS qalum_oidc_provider_meta (
  tenant_id TEXT NOT NULL,
  provider_id TEXT NOT NULL,
  admin_groups_json TEXT NOT NULL DEFAULT '[]',
  labels_json TEXT NOT NULL DEFAULT '{}',
  updated_at TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (tenant_id, provider_id)
);

ALTER TABLE qalum_oidc_provider_meta ENABLE ROW LEVEL SECURITY;
ALTER TABLE qalum_oidc_provider_meta FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS qalum_oidc_provider_meta_tenant_isolation ON qalum_oidc_provider_meta;
CREATE POLICY qalum_oidc_provider_meta_tenant_isolation ON qalum_oidc_provider_meta
  USING (tenant_id = current_setting('pangolin.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('pangolin.tenant_id', true));

-- +goose Down
SELECT 1;
