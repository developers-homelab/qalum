#!/bin/sh
# Release binaries of qalum for every platform (docs/RELEASING.md).
#
#   ci/build-binaries.sh <cli|compose|server>
#
# Writes .release/files/<name>-<version>-<platform>[.exe], the version from .release/version (ci/release-version.sh):
#   cli     qalum          ./cmd/qalum
#   compose qalum-compose  ./cmd/qalum-compose, the compose plugin (ST-032); the installers put it in the
#                          cli-plugins directory next to the CLI
#   server  qalum-server   ./cmd/qalum-server, with the console that is in internal/server/transport/console/assets/dist (the
#                          pipeline builds it and runs the release check first, CN-072)
# for linux-x64, linux-arm64, darwin-x64, darwin-arm64, windows-x64 and windows-arm64. Every build is CGO_ENABLED=0,
# so Go cross-compiles them all here and the Linux files are static (no musl or glibc variant).
#
# server also writes the files of the server image's release target (deployments/docker/Dockerfile), per Linux
# platform, under the platform's GOOS/GOARCH as BuildKit names them (TARGETOS/TARGETARCH):
#   .release/image/linux/<amd64|arm64>/qalum-server   a copy of the Linux binary above, the very file released
#   .release/image/linux/<amd64|arm64>/seedadmin      ./cmd/seedadmin, which ships in the image only
#
# The version comes from -ldflags, as v<version>:
#   cli     the source says v<X.Y.Z>-dev (internal/cli/commands/root.go); `qalum version`, `qalum daemon status`
#   compose the source says v<X.Y.Z>-dev (cmd/qalum-compose/main.go); `Version` in its plugin metadata (CD-129),
#           without the v
#   server  the source says v<X.Y.Z>-dev (cmd/qalum-server/main.go); `qalum-server -version`, its first log line
# -X names a variable by its import path and does nothing when there is no such variable, so the binary for the
# machine running this script is run, and must say v<version>.
set -eu
export GOWORK=off

die() { printf 'build-binaries: %s\n' "$*" >&2; exit 1; }

[ $# -eq 1 ] || die "usage: $0 <cli|compose|server>"
case $1 in
	cli)     name=qalum;         pkg=./cmd/qalum ;;
	compose) name=qalum-compose; pkg=./cmd/qalum-compose ;;
	server)  name=qalum-server;  pkg=./cmd/qalum-server ;;
	*)       die "unknown part '$1' (cli, compose or server)" ;;
esac

root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root"
[ -s .release/version ] || die ".release/version is missing: ci/release-version.sh writes it"
version=$(cat .release/version)

# The same check as the Dockerfile's builder stage: the runner's Go must be the toolchain go.mod pins.
want=$(sed -n 's/^toolchain //p' go.mod)
have=$(go env GOVERSION)
[ "$have" = "$want" ] || die "this runner has $have, go.mod pins $want: align the Go toolchain in .github/workflows/release.yml"

ldflags="-s -w"
case $name in
	qalum)
		m=github.com/developers-homelab/qalum/internal/cli
		ldflags="$ldflags -X $m/commands.version=v$version"
		ask=version ;;
	qalum-compose)
		ldflags="$ldflags -X main.version=v$version"
		ask=qalum-cli-plugin-metadata ;;
	qalum-server)
		ldflags="$ldflags -X main.version=v$version"
		ask=-version ;;
esac
host=$(go env GOHOSTOS)/$(go env GOHOSTARCH)

mkdir -p .release/files
[ "$name" != qalum-server ] || rm -rf .release/image
for target in \
	linux/amd64/linux-x64 linux/arm64/linux-arm64 \
	darwin/amd64/darwin-x64 darwin/arm64/darwin-arm64 \
	windows/amd64/windows-x64 windows/arm64/windows-arm64
do
	goos=${target%%/*}
	rest=${target#*/}
	goarch=${rest%%/*}
	platform=${rest#*/}
	case $goos in windows) ext=.exe ;; *) ext= ;; esac
	out=.release/files/$name-$version-$platform$ext
	CGO_ENABLED=0 GOOS=$goos GOARCH=$goarch go build -trimpath -ldflags "$ldflags" -o "$out" "$pkg"
	printf 'build-binaries: %s\n' "$out"
	if [ "$name" = qalum-server ] && [ "$goos" = linux ]; then
		img=.release/image/$goos/$goarch
		mkdir -p "$img"
		cp "$out" "$img/qalum-server"
		CGO_ENABLED=0 GOOS=$goos GOARCH=$goarch go build -trimpath -ldflags "-s -w" -o "$img/seedadmin" ./cmd/seedadmin
		printf 'build-binaries: %s/qalum-server, %s/seedadmin\n' "$img" "$img"
	fi
	if [ "$goos/$goarch" = "$host" ]; then
		said=$("$out" $ask)
		if [ "$name" = qalum-compose ]; then
			said="$name v$(printf '%s' "$said" | sed -n 's/.*"Version":"\([^"]*\)".*/\1/p')"
		fi
		[ "$said" = "$name v$version" ] || die "$out says '$said', not '$name v$version': an -X name above no longer matches the source"
		printf 'build-binaries: %s says %s\n' "$out" "$said"
		checked=1
	fi
done
[ -n "${checked:-}" ] || die "none of the platforms is this machine's ($host), so no binary's version was checked"
