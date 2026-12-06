#!/bin/sh
# Release version, tag, and branch validation for qalum (docs/RELEASING.md).
#
# Usage:
#   ci/release-version.sh [--skip-branch-check] <tag>
#   ci/release-version.sh --check-branch <main|rc|develop>
#   ci/release-version.sh --develop [custom_version]
#
# Tag rules (Go SemVer convention; all parts share one version):
#   vX.Y.Z                        Official release on `main` only
#   vX.Y.Z-(alpha|beta|rc).N      Prerelease on `rc` only (N >= 1)
#
# Source version files (all 6 MUST match the tag literally on `main` and `rc`):
#   cli       internal/cli/commands/root.go        var version = "v<version>"
#   compose   cmd/qalum-compose/main.go            var version = "v<version>"
#   server    cmd/qalum-server/main.go             var version = "v<version>"
#   desktop   desktop/Directory.Build.props        <Version ...><version></Version>
#             (desktop/src/Qalum.Desktop/Qalum.Desktop.csproj MUST inherit it)
#   console   web/console/package.json             "version": "<version>"
#   docs      docs/website/package.json            "version": "<version>"
#
# Outputs written under .release/ (release & --develop modes):
#   .release/version              SemVer without leading v (e.g. 0.8.0, 0.8.0-rc.1, 0.8.0-dev.a1b2c3d)
#   .release/tag                  GitHub Release tag (v0.8.0, v0.8.0-rc.1, dev)
#   .release/channel              main | rc | develop
#   .release/prerelease           true | false
#   .release/is_latest            true | false
#   .release/qalum-server.tags    Comma-separated GHCR image tags
set -eu

die() { printf 'release-version: %s\n' "$*" >&2; exit 1; }

root=$(cd "$(dirname "$0")/.." && pwd)
N='(0|[1-9][0-9]*)'
PRE_STAGE='(alpha|beta|rc)'

go_sources="internal/cli/commands/root.go cmd/qalum-compose/main.go cmd/qalum-server/main.go"
desktop_props="desktop/Directory.Build.props"
desktop_csproj="desktop/src/Qalum.Desktop/Qalum.Desktop.csproj"
json_sources="web/console/package.json docs/website/package.json"

matches() { printf '%s\n' "$1" | grep -Eq "$2"; }

# Extract versions from each source file.
read_go_version() {
	sed -n 's/^var version = "\(.*\)"$/\1/p' "$root/$1" 2>/dev/null | head -n 1 || true
}

read_desktop_props_version() {
	sed -n 's/.*<Version[^>]*>\([^<]*\)<\/Version>.*/\1/p' "$root/$desktop_props" 2>/dev/null | head -n 1 || true
}

read_csproj_overrides() {
	grep -E '<(Version|InformationalVersion)>' "$root/$desktop_csproj" 2>/dev/null | head -n 1 || true
}

read_json_version() {
	sed -n 's/^[[:space:]]*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$root/$1" 2>/dev/null | head -n 1 || true
}

# Verify all 6 source locations literally match expected SemVer (without leading v).
assert_sources_match() {
	want_ver=$1
	want_v="v$want_ver"
	context=$2

	for f in $go_sources; do
		got=$(read_go_version "$f")
		[ "$got" = "$want_v" ] || die "$context: $f says '${got:-<none>}', expected '$want_v' (run: sh ci/bump-version.sh $want_ver)"
	done

	got=$(read_desktop_props_version)
	[ "$got" = "$want_ver" ] || die "$context: $desktop_props says '${got:-<none>}', expected '$want_ver' (run: sh ci/bump-version.sh $want_ver)"

	override=$(read_csproj_overrides)
	[ -z "$override" ] || die "$context: $desktop_csproj must not hardcode <Version> or <InformationalVersion>; inherit from $desktop_props"

	for f in $json_sources; do
		got=$(read_json_version "$f")
		[ "$got" = "$want_ver" ] || die "$context: $f says '${got:-<none>}', expected '$want_ver' (run: sh ci/bump-version.sh $want_ver)"
	done
}

# Stage rank for prerelease ordering: alpha(1) < beta(2) < rc(3)
stage_rank() {
	case "$1" in
		alpha) echo 1 ;;
		beta)  echo 2 ;;
		rc)    echo 3 ;;
		*)     echo 0 ;;
	esac
}

write_outputs() {
	out_ver=$1
	out_tag=$2
	out_channel=$3
	out_pre=$4
	out_latest=$5
	out_img_tags=$6

	out="$root/.release"
	mkdir -p "$out"
	rm -f "$out"/*.tags
	printf '%s\n' "$out_ver" > "$out/version"
	printf '%s\n' "$out_tag" > "$out/tag"
	printf '%s\n' "$out_channel" > "$out/channel"
	printf '%s\n' "$out_pre" > "$out/prerelease"
	printf '%s\n' "$out_latest" > "$out/is_latest"
	printf '%s\n' "$out_img_tags" > "$out/qalum-server.tags"

	printf 'release-version: %s (tag=%s, channel=%s, prerelease=%s, latest=%s)\n' \
		"$out_ver" "$out_tag" "$out_channel" "$out_pre" "$out_latest"
	printf '  qalum-server image tags: %s\n' "$out_img_tags"
}

# ---------------------------------------------------------------- --check-branch mode
if [ "${1:-}" = "--check-branch" ]; then
	[ $# -eq 2 ] || die "usage: $0 --check-branch <main|rc|develop>"
	branch=$2
	case "$branch" in
		develop)
			cur=$(read_go_version "internal/cli/commands/root.go")
			printf 'release-version: branch develop has no version restriction (root.go=%s)\n' "${cur:-<none>}"
			exit 0
			;;
		main|rc)
			raw=$(read_go_version "internal/cli/commands/root.go")
			[ -n "$raw" ] || die "branch $branch: internal/cli/commands/root.go has no var version"
			case "$raw" in
				v*) ver=${raw#v} ;;
				*)  die "branch $branch: internal/cli/commands/root.go says '$raw' (must start with 'v')" ;;
			esac
			if [ "$branch" = "main" ]; then
				matches "$ver" "^$N\.$N\.$N\$" ||
					die "branch main only accepts official SemVer X.Y.Z without prerelease/-dev suffix (got '$raw')"
			else
				matches "$ver" "^$N\.$N\.$N-$PRE_STAGE\.[1-9][0-9]*\$" ||
					die "branch rc only accepts prerelease SemVer X.Y.Z-(alpha|beta|rc).N (got '$raw')"
			fi
			assert_sources_match "$ver" "branch $branch"
			printf 'release-version: branch %s source versions verified (%s)\n' "$branch" "$raw"
			exit 0
			;;
		*)
			die "unknown branch '$branch' for --check-branch (expected main, rc, or develop)"
			;;
	esac
fi

# ---------------------------------------------------------------- --develop mode
if [ "${1:-}" = "--develop" ]; then
	[ $# -le 2 ] || die "usage: $0 --develop [custom_version]"
	custom=${2:-}
	sha=$(git -C "$root" rev-parse --short=7 HEAD 2>/dev/null || echo "nogit")
	if [ -n "$custom" ]; then
		ver=${custom#v}
		matches "$ver" "^$N\.$N\.$N(-[0-9A-Za-z.-]+)?\$" ||
			die "invalid develop version_override '$custom': must be SemVer-compatible (e.g. 0.8.0-dev.1)"
	else
		raw=$(read_go_version "internal/cli/commands/root.go")
		stripped=${raw#v}
		base=$(printf '%s\n' "$stripped" | sed -n -E "s/^($N\.$N\.$N).*$/\1/p" | head -n 1 || true)
		[ -n "$base" ] || base="0.0.0"
		ver="${base}-dev.${sha}"
	fi
	write_outputs "$ver" "dev" "develop" "true" "false" "dev,dev-${sha}"
	exit 0
fi

# ---------------------------------------------------------------- tag release mode
skip_branch_check=0
if [ "${1:-}" = "--skip-branch-check" ]; then
	skip_branch_check=1
	shift
fi

[ $# -eq 1 ] || die "usage: $0 [--skip-branch-check] <tag>"
tag=$1
[ -n "$tag" ] || die "no tag: this pipeline runs only for tag events"

if matches "$tag" "^v$N\.$N\.$N\$"; then
	channel=main
	prerelease=false
	version=${tag#v}
	stage=""
	pre_num=""
elif matches "$tag" "^v$N\.$N\.$N-$PRE_STAGE\.[1-9][0-9]*\$"; then
	channel=rc
	prerelease=true
	version=${tag#v}
	pre_part=${version#*-}
	stage=${pre_part%.*}
	pre_num=${pre_part#*.}
else
	die "tag '$tag' is not a valid Go SemVer release tag: expected vX.Y.Z (main) or vX.Y.Z-(alpha|beta|rc).N (rc)"
fi

core=${version%%-*}
major=${core%%.*}
rest=${core#*.}
minor=${rest%%.*}
patch=${rest#*.}

# ---------------------------------------------------------------- branch ancestry check
if [ "$skip_branch_check" -eq 0 ]; then
	main_ref=${RELEASE_MAIN_REF:-refs/remotes/origin/main}
	rc_ref=${RELEASE_RC_REF:-refs/remotes/origin/rc}
	if [ "$channel" = "main" ]; then
		git -C "$root" rev-parse --verify --quiet "${main_ref}^{commit}" >/dev/null 2>&1 ||
			die "cannot verify main branch ancestry: ref '$main_ref' not found (fetch origin main first)"
		git -C "$root" merge-base --is-ancestor HEAD "$main_ref" >/dev/null 2>&1 ||
			die "official release tag $tag MUST point to a commit on main ($main_ref)"
	else
		git -C "$root" rev-parse --verify --quiet "${rc_ref}^{commit}" >/dev/null 2>&1 ||
			die "cannot verify rc branch ancestry: ref '$rc_ref' not found (fetch origin rc first)"
		git -C "$root" merge-base --is-ancestor HEAD "$rc_ref" >/dev/null 2>&1 ||
			die "prerelease tag $tag MUST point to a commit on rc ($rc_ref)"
	fi
fi

# ---------------------------------------------------------------- tag history & ordering
others=$(git -C "$root" tag -l | grep -v -x -F "$tag" || true)

# All other official tags as "major minor patch" per line.
official_triples=$(printf '%s\n' "$others" | grep -E "^v$N\.$N\.$N\$" | sed -E 's/^v([0-9]+)\.([0-9]+)\.([0-9]+)$/\1 \2 \3/' | sort -u || true)

has_official() {
	printf '%s\n' "$official_triples" | grep -q -x "$1 $2 $3"
}

later_minor_release() {
	printf '%s\n' "$official_triples" | while read -r a b c; do
		[ -n "$a" ] || continue
		if [ "$a" -gt "$1" ] || { [ "$a" -eq "$1" ] && [ "$b" -gt "$2" ]; }; then
			printf 'v%s.%s.%s\n' "$a" "$b" "$c"
			break
		fi
	done
}

later_official_release() {
	printf '%s\n' "$official_triples" | while read -r a b c; do
		[ -n "$a" ] || continue
		if [ "$a" -gt "$1" ] ||
			{ [ "$a" -eq "$1" ] && [ "$b" -gt "$2" ]; } ||
			{ [ "$a" -eq "$1" ] && [ "$b" -eq "$2" ] && [ "$c" -gt "$3" ]; }; then
			printf 'v%s.%s.%s\n' "$a" "$b" "$c"
			break
		fi
	done
}

highest_num() { sort -n | tail -n 1; }

if [ "$channel" = "main" ]; then
	if [ "$patch" -eq 0 ]; then
		later=$(later_minor_release "$major" "$minor")
		[ -z "$later" ] || die "$tag comes after official release $later: versions do not go back"
	else
		has_official "$major" "$minor" 0 || die "$tag requires base official release v$major.$minor.0 first"
		last_patch=$(printf '%s\n' "$official_triples" | awk -v maj="$major" -v min="$minor" '$1 == maj && $2 == min && $3 > 0 { print $3 }' | highest_num)
		[ -z "$last_patch" ] || [ "$patch" -gt "$last_patch" ] || die "$tag is not above earlier bug-fix release v$major.$minor.$last_patch"
	fi
else
	! has_official "$major" "$minor" "$patch" || die "v$major.$minor.$patch is already officially released; prerelease $tag must come before release"
	if [ "$patch" -eq 0 ]; then
		later=$(later_minor_release "$major" "$minor")
		[ -z "$later" ] || die "$tag comes after official release $later: versions do not go back"
	else
		has_official "$major" "$minor" 0 || die "$tag requires base official release v$major.$minor.0 before patch prereleases"
		last_patch=$(printf '%s\n' "$official_triples" | awk -v maj="$major" -v min="$minor" '$1 == maj && $2 == min && $3 > 0 { print $3 }' | highest_num)
		[ -z "$last_patch" ] || [ "$patch" -gt "$last_patch" ] || die "$tag cannot precede or match existing patch release v$major.$minor.$last_patch"
	fi

	# Check prerelease stage precedence & monotonic number for vX.Y.Z.
	my_rank=$(stage_rank "$stage")
	higher_stage=$(printf '%s\n' "$others" | grep -E "^v$major\.$minor\.$patch-$PRE_STAGE\.[1-9][0-9]*\$" | while IFS= read -r ot; do
		[ -n "$ot" ] || continue
		op=${ot#*-}
		os=${op%.*}
		if [ "$(stage_rank "$os")" -gt "$my_rank" ]; then
			printf '%s\n' "$ot"
			break
		fi
	done || true)
	[ -z "$higher_stage" ] || die "$tag cannot regress below higher prerelease stage $higher_stage"

	last_pre=$(printf '%s\n' "$others" | sed -n -E "s/^v$major\.$minor\.$patch-$stage\.([1-9][0-9]*)\$/\1/p" | highest_num)
	[ -z "$last_pre" ] || [ "$pre_num" -gt "$last_pre" ] || die "$tag is not above earlier prerelease v$major.$minor.$patch-$stage.$last_pre"
fi

# ---------------------------------------------------------------- source version check
assert_sources_match "$version" "tag $tag"

# ---------------------------------------------------------------- outputs
if [ "$channel" = "main" ]; then
	later_any=$(later_official_release "$major" "$minor" "$patch")
	if [ -z "$later_any" ]; then
		is_latest=true
		img_tags="${version},${major}.${minor},latest"
	else
		is_latest=false
		img_tags="${version},${major}.${minor}"
	fi
else
	is_latest=false
	img_tags="${version},rc"
fi

write_outputs "$version" "$tag" "$channel" "$prerelease" "$is_latest" "$img_tags"
exit 0
