#!/bin/sh
# SDK-container publishing of Qalum Desktop only: a self-contained single file per runtime.
# Desktop is a plugin; the qalum CLI is never built or packaged here (the release builds it, ci/build-binaries.sh).
# desktop/scripts/package.py then packs desktop/artifacts/publish/<rid>/.
#   sh desktop/scripts/publish.sh [version]
# QALUM_DESKTOP_RIDS narrows the runtimes; QALUM_DESKTOP_BUILD_DIR moves the intermediate build output.
set -eu
root=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
cd "$root/desktop"
version=${1:-$(sed -n 's/^var version = "v\(.*\)"$/\1/p' "$root/internal/cli/commands/root.go")}
case "$version" in ''|*[!a-zA-Z0-9.+-]*) echo 'Invalid version' >&2; exit 1;; esac
for rid in ${QALUM_DESKTOP_RIDS:-win-x64 win-arm64 linux-x64 linux-arm64 osx-x64 osx-arm64}; do
    case "$rid" in win-x64|win-arm64|linux-x64|linux-arm64|osx-x64|osx-arm64) ;; *) echo "Unsupported RID: $rid" >&2; exit 1;; esac
    destination="$root/desktop/artifacts/publish/$rid"
    # A stale multi-file publish must not survive next to the single file.
    rm -rf "$destination"
    dotnet publish src/Qalum.Desktop/Qalum.Desktop.csproj -c Release -r "$rid" --self-contained true \
        --artifacts-path "${QALUM_DESKTOP_BUILD_DIR:-$root/desktop/artifacts/build}" \
        -p:PublishAot=false -p:PublishSingleFile=true -p:IncludeNativeLibrariesForSelfExtract=true \
        -p:Version="$version" -p:InformationalVersion="v$version" -o "$destination"
done
