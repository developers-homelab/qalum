-- +goose Up
-- Runtime credentials inherit pangolin_app. Ownership and DDL stay with the
-- administrator who runs the deployment migrator. Tenant policies stay active.
GRANT USAGE ON SCHEMA public TO pangolin_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON
  qalum_role_grant_sources,
  qalum_oidc_provider_meta,
  qalum_external_identities,
  qalum_sessions,
  qalum_remote_devices
TO pangolin_app;

-- +goose Down
SELECT 1;
