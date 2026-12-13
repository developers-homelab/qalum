#!/bin/sh
# Verify the shipped migrator CLI and application RBAC against PostgreSQL 16.
# Owns only an ephemeral container and a temporary server binary.
set -eu
export GOWORK=off
tmp_dir=$(mktemp -d)
container="qalum-postgres-ci-$(basename "$tmp_dir")"
container_id=""
cleanup() {
	if [ -n "$container_id" ]; then
		docker rm -f "$container_id" >/dev/null 2>&1 || true
	fi
	rm -rf "$tmp_dir"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
container_id=$(MSYS_NO_PATHCONV=1 docker run -d --name "$container" --tmpfs /var/lib/postgresql/data \
	-p 127.0.0.1::5432 -e POSTGRES_PASSWORD=qalum-ci-only postgres:16-alpine)
attempt=0
until docker exec "$container" pg_isready -h 127.0.0.1 -U postgres >/dev/null 2>&1; do
	attempt=$((attempt + 1))
	if [ "$attempt" -ge 30 ]; then
		docker logs "$container"
		exit 1
	fi
	sleep 1
done
port=$(docker inspect --format '{{(index (index .NetworkSettings.Ports "5432/tcp") 0).HostPort}}' "$container")
binary="$tmp_dir/qalum-server"
if [ "$(go env GOOS)" = "windows" ]; then
	binary=$(cygpath -m "$binary.exe")
fi
go build -o "$binary" ./cmd/qalum-server
QALUM_TEST_SERVER_BINARY="$binary" \
QALUM_TEST_POSTGRES_ADMIN_URL="postgres://postgres:qalum-ci-only@127.0.0.1:$port/postgres?sslmode=disable" \
	go test -count=1 -v -tags integration ./internal/server/foundation ./internal/server/modules/access/application ./internal/server \
	-run '^Test(LegacyRoleSourcesUpgradeWithoutChangingOwnership|FrameworkUpgradeBackfillsBelowApplicationVersion|ClaimRoleOriginsPreserveManualGrantsAndAccountCleanup|PostgresAdministratorMigratesAndRuntimeCannotDDL)$'
