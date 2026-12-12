#!/bin/sh
set -eu

# Runs as the deployment's PostgreSQL administrator, including for an existing
# data volume. No passwords or privilege flags of existing roles are changed.
psql -v ON_ERROR_STOP=1 --set=app_password="$QALUM_POSTGRES_APP_PASSWORD" <<'SQL'
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname='pangolin_app') THEN
  CREATE ROLE pangolin_app NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS;
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname='pangolin_worker') THEN
  CREATE ROLE pangolin_worker NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS;
 END IF;
END $$;
SELECT format('CREATE ROLE qalum_app LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS PASSWORD %L', :'app_password')
WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname='qalum_app')
\gexec
GRANT pangolin_app TO qalum_app;
SQL
