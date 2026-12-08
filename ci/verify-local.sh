#!/bin/sh
# Local offline CI verification equivalent to .github/workflows/ci.yml (zero GitHub Actions usage).
#
# Usage:
#   sh ci/verify-local.sh [--fast] [--docker] [--integration] [--check-branch <main|rc|develop>]
#
# Options:
#   --fast                Skip `npm ci` when node_modules already exists
#   --docker              Also run `docker build` for deployments/docker/Dockerfile
#   --integration         Also run `go test -count=1 -tags integration ./...`
#   --check-branch <br>   Validate source versions against target branch rules (main|rc|develop)
set -eu

fast=0
run_docker=0
run_integration=0
check_branch=""

while [ $# -gt 0 ]; do
	case "$1" in
		--fast) fast=1; shift ;;
		--docker) run_docker=1; shift ;;
		--integration) run_integration=1; shift ;;
		--check-branch)
			[ $# -ge 2 ] || { echo "missing value for --check-branch" >&2; exit 2; }
			check_branch=$2
			shift 2
			;;
		-h|--help)
			sed -n '2,13p' "$0"
			exit 0
			;;
		*)
			echo "unknown option: $1" >&2
			exit 2
			;;
	esac
done

root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root"

step() { printf '\n==> %s\n' "$1"; }

# Always restore internal/server/transport/console/assets/dist to clean CN-071 placeholder state on exit.
cleanup_console_dist() {
	if [ -d "$root/internal/server/transport/console/assets/dist" ]; then
		find "$root/internal/server/transport/console/assets/dist" -mindepth 1 ! -name '.gitkeep' -exec rm -rf {} + 2>/dev/null || true
	fi
}
trap cleanup_console_dist EXIT

if [ -n "$check_branch" ]; then
	step "Version pre-flight check (--check-branch $check_branch)"
	sh ci/release-version.sh --check-branch "$check_branch"
fi

step "Shell syntax & release-version scenarios"
sh -n ci/release-version.sh ci/build-binaries.sh ci/bump-version.sh ci/test/release-version.sh ci/verify-local.sh scripts/qalum-installer.sh
sh ci/test/release-version.sh

if command -v actionlint >/dev/null 2>&1; then
	step "GitHub Actions static check (actionlint)"
	actionlint
fi

step "Go format, vet, build & unit tests (CN-071 clean checkout)"
cleanup_console_dist
unformatted=$(gofmt -l .)
if [ -n "$unformatted" ]; then
	echo "gofmt would reformat:" >&2
	echo "$unformatted" >&2
	exit 1
fi
go vet ./...
go vet -tags integration ./...
go build ./...
go test -count=1 ./...

if [ "$run_integration" -eq 1 ]; then
	step "Go integration tests"
	go test -count=1 -tags integration ./...
fi

step "Desktop unit tests (.NET)"
(cd desktop && dotnet test Qalum.Desktop.slnx -c Release --artifacts-path artifacts/ci-test)

step "Web Console build & CN-072 embedded release check"
(
	cd web/console
	if [ "$fast" -eq 0 ] || [ ! -d node_modules ]; then
		npm ci
	fi
	npm run build
)
QALUM_RELEASE=1 go test -count=1 ./internal/server/transport/console/assets/
cleanup_console_dist

step "Docusaurus docs website typecheck & build"
(
	cd docs/website
	if [ "$fast" -eq 0 ] || [ ! -d node_modules ]; then
		npm ci
	fi
	npm run typecheck
	npm run build
)

if [ "$run_docker" -eq 1 ]; then
	step "Docker image build verification"
	docker build --file deployments/docker/Dockerfile --tag qalum-server:local-ci .
fi

printf '\nAll local CI checks passed.\n'
