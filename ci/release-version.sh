#!/bin/sh
# Release version of qalum from the git tag being built (docs/RELEASING.md).
#
#   ci/release-version.sh <tag>
#
# Tags; every tag releases all parts (CLI, compose plugin, Desktop, server), which always share one version:
#   X.Y, X.Y.0           release X.Y.0
#   X.Y.0-beta.N         beta N of X.Y.0
#   X.Y.Z                bug-fix release, Z >= 1, on top of the release X.Y
#
# Checks, against the other tags of the repository (the caller fetches them first):
#   - a release X.Y: no other tag for X.Y (X.Y and X.Y.0 are the same release) and no release of a later X.Y;
#   - a beta X.Y.0-beta.N: X.Y not released yet, no release of a later X.Y, N above every earlier beta of X.Y.0;
#   - a bug fix X.Y.Z: the release X.Y exists, Z above every earlier bug fix on X.Y.
# Then the source of every part must be heading for the tag's version. Each Go source carries
# `var version = "v<X.Y.Z>-dev"` (replaced at build time via -ldflags in ci/build-binaries.sh), and Desktop carries
# `<InformationalVersion>v<X.Y.Z>-dev</InformationalVersion>`; X.Y.Z must equal the tag's version without -beta.N:
#   cli      internal/cli/commands/root.go
#   compose  cmd/qalum-compose/main.go (the compose plugin ships with the CLI and shares its version)
#   server   cmd/qalum-server/main.go
#   desktop  desktop/src/Qalum.Desktop/Qalum.Desktop.csproj
#
# Writes, for the pipeline's next steps:
#   .release/version              the version
#   .release/qalum-server.tags    the image tags (comma separated): the version, and for a tag X.Y also X.Y itself,
#                                 so that the image of a release exists under the tag's own name
set -eu

die() { printf 'release-version: %s\n' "$*" >&2; exit 1; }

[ $# -eq 1 ] || die "usage: $0 <tag>"
tag=$1
[ -n "$tag" ] || die "no tag: this pipeline runs only for tag events"

root=$(cd "$(dirname "$0")/.." && pwd)
N='(0|[1-9][0-9]*)'
go_sources="internal/cli/commands/root.go cmd/qalum-compose/main.go cmd/qalum-server/main.go"
desktop_csproj="desktop/src/Qalum.Desktop/Qalum.Desktop.csproj"

# ---------------------------------------------------------------- the tag
matches() { printf '%s\n' "$1" | grep -Eq "$2"; }

if matches "$tag" "^$N\.$N(\.0)?\$"; then
	kind=release
elif matches "$tag" "^$N\.$N\.0-beta\.[1-9][0-9]*\$"; then
	kind=beta
elif matches "$tag" "^$N\.$N\.[1-9][0-9]*\$"; then
	kind=fix
else
	die "tag '$tag' is not a release tag: X.Y, X.Y.0, X.Y.0-beta.N, or X.Y.Z with Z >= 1 (no v prefix, no part prefix: the CLI and the server share one version)"
fi

major=${tag%%.*}
rest=${tag#*.}
minor=${rest%%.*}
case $kind in
	release) version="$major.$minor.0" ;;
	beta)    version=$tag; beta=${tag##*.} ;;
	fix)     version=$tag; patch=${tag##*.} ;;
esac

# ---------------------------------------------------------------- the other release tags
others=$(git -C "$root" tag -l | grep -v -x -F "$tag" || true)

# Releases: "major minor" per line.
releases=$(printf '%s\n' "$others" | grep -E "^$N\.$N(\.0)?\$" | sed -E 's/^([0-9]+)\.([0-9]+)(\.0)?$/\1 \2/' | sort -u || true)
released() { printf '%s\n' "$releases" | grep -q -x "$1 $2"; }
later_release() {   # the first release after X.Y, if any
	printf '%s\n' "$releases" | while read -r a b; do
		[ -n "$a" ] || continue
		if [ "$a" -gt "$1" ] || { [ "$a" -eq "$1" ] && [ "$b" -gt "$2" ]; }; then echo "$a.$b"; break; fi
	done
}
highest() { sort -n | tail -n 1; }

case $kind in
	release)
		! released "$major" "$minor" || die "$major.$minor is already released under another tag ($major.$minor or $major.$minor.0)"
		later=$(later_release "$major" "$minor")
		[ -z "$later" ] || die "$major.$minor.0 comes after the release $later: versions do not go back"
		;;
	beta)
		! released "$major" "$minor" || die "$major.$minor is already released; a beta comes before its release"
		later=$(later_release "$major" "$minor")
		[ -z "$later" ] || die "$version comes after the release $later: versions do not go back"
		last=$(printf '%s\n' "$others" | sed -n "s/^$major\.$minor\.0-beta\.\([1-9][0-9]*\)\$/\1/p" | highest)
		[ -z "$last" ] || [ "$beta" -gt "$last" ] || die "beta $beta of $major.$minor.0 is not above the earlier beta $last"
		;;
	fix)
		released "$major" "$minor" || die "$version needs the release $major.$minor (tag $major.$minor or $major.$minor.0); a bug fix keeps major.minor"
		last=$(printf '%s\n' "$others" | sed -n "s/^$major\.$minor\.\([1-9][0-9]*\)\$/\1/p" | highest)
		[ -z "$last" ] || [ "$patch" -gt "$last" ] || die "$version is not above the earlier bug fix $major.$minor.$last"
		;;
esac

# ---------------------------------------------------------------- the version in the source
core=${version%%-*}
for f in $go_sources; do
	s=$(sed -n 's/^var version = "\(.*\)"$/\1/p' "$root/$f" 2>/dev/null || true)
	[ "$s" = "v$core-dev" ] || die "tag $tag is version $version, but $f says '${s:-<none>}'; every source must say 'v$core-dev': set them, commit, and tag that commit (docs/RELEASING.md)"
done
ds=$(sed -n 's/.*<InformationalVersion>\(.*\)<\/InformationalVersion>.*/\1/p' "$root/$desktop_csproj" 2>/dev/null || true)
[ "$ds" = "v$core-dev" ] || die "tag $tag is version $version, but $desktop_csproj says '${ds:-<none>}'; every source must say 'v$core-dev': set them, commit, and tag that commit (docs/RELEASING.md)"

# ---------------------------------------------------------------- outputs
out="$root/.release"
mkdir -p "$out"
rm -f "$out"/*.tags
printf '%s\n' "$version" > "$out/version"
names=$version
[ "$tag" = "$version" ] || names="$version $tag"     # a tag X.Y: the image is also published as X.Y
t=
for n in $names; do t="${t:+$t,}$n"; done
printf '%s\n' "$t" > "$out/qalum-server.tags"
printf 'release-version: qalum and qalum-server %s (tag %s)\n' "$version" "$tag"
printf '  qalum-server image: %s\n' "$t"
exit 0
