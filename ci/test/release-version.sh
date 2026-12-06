#!/bin/sh
# Scenarios of ci/release-version.sh (docs/RELEASING.md):
# verifies tag formats, branch ancestry (main vs rc), source version matching (all 6 files),
# monotonic ordering, is_latest calculation, --check-branch PR gates, and --develop mode.
#
#   sh ci/test/release-version.sh
#
# Every scenario runs in a throwaway repository under /tmp; nothing touches the real repository.
set -eu

script=$(cd "$(dirname "$0")/.." && pwd)/release-version.sh
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
pass=0
fail=0

# Build a throwaway git repo with source files at the requested versions.
# Usage: repo <ver> [existing_tags...]
# Overrides: CLI_VER, COMPOSE_VER, SERVER_VER, DESKTOP_VER, CSPROJ_OVERRIDE, CONSOLE_VER, DOCS_VER
# Branch layout: creates commit on BRANCH (default: main) and sets refs/remotes/origin/<BRANCH>
# plus optional EXTRA_BRANCH refs.
repo() {
	base_ver=$1
	shift
	r="$work/r$((pass + fail))"
	mkdir -p \
		"$r/ci" \
		"$r/internal/cli/commands" \
		"$r/cmd/qalum-server" \
		"$r/cmd/qalum-compose" \
		"$r/desktop/src/Qalum.Desktop" \
		"$r/web/console" \
		"$r/docs/website"
	cp "$script" "$r/ci/release-version.sh"

	cli_v=${CLI_VER:-v$base_ver}
	compose_v=${COMPOSE_VER:-v$base_ver}
	server_v=${SERVER_VER:-v$base_ver}
	desktop_v=${DESKTOP_VER:-$base_ver}
	console_v=${CONSOLE_VER:-$base_ver}
	docs_v=${DOCS_VER:-$base_ver}
	csproj_ov=${CSPROJ_OVERRIDE:-}

	[ "$cli_v" = - ] || printf 'package commands\n\nvar version = "%s"\n' "$cli_v" > "$r/internal/cli/commands/root.go"
	[ "$compose_v" = - ] || printf 'package main\n\nvar version = "%s"\n' "$compose_v" > "$r/cmd/qalum-compose/main.go"
	[ "$server_v" = - ] || printf 'package main\n\nvar version = "%s"\n' "$server_v" > "$r/cmd/qalum-server/main.go"
	[ "$desktop_v" = - ] || printf '<Project><PropertyGroup><Version Condition="'"'"'$(Version)'"'"' == '"''"'">%s</Version></PropertyGroup></Project>\n' "$desktop_v" > "$r/desktop/Directory.Build.props"
	if [ -n "$csproj_ov" ]; then
		printf '<Project><PropertyGroup><InformationalVersion>%s</InformationalVersion></PropertyGroup></Project>\n' "$csproj_ov" > "$r/desktop/src/Qalum.Desktop/Qalum.Desktop.csproj"
	else
		printf '<Project><PropertyGroup><OutputType>WinExe</OutputType></PropertyGroup></Project>\n' > "$r/desktop/src/Qalum.Desktop/Qalum.Desktop.csproj"
	fi
	[ "$console_v" = - ] || printf '{\n  "name": "qalum-console",\n  "version": "%s"\n}\n' "$console_v" > "$r/web/console/package.json"
	[ "$docs_v" = - ] || printf '{\n  "name": "qalum-docs",\n  "version": "%s"\n}\n' "$docs_v" > "$r/docs/website/package.json"

	branch=${BRANCH:-main}
	git -C "$r" init -q -b "$branch"
	git -C "$r" -c user.name=t -c user.email=t@t add -A
	git -C "$r" -c user.name=t -c user.email=t@t commit -q -m "commit on $branch"
	head_sha=$(git -C "$r" rev-parse HEAD)
	git -C "$r" update-ref "refs/remotes/origin/$branch" "$head_sha"

	# Create an unrelated commit on the other branch so ancestry checks can distinguish them.
	other_branch=${OTHER_BRANCH:-}
	if [ -n "$other_branch" ]; then
		git -C "$r" checkout -q --orphan "$other_branch"
		git -C "$r" -c user.name=t -c user.email=t@t commit -q --allow-empty -m "unrelated $other_branch"
		other_sha=$(git -C "$r" rev-parse HEAD)
		git -C "$r" update-ref "refs/remotes/origin/$other_branch" "$other_sha"
		git -C "$r" checkout -q "$branch"
	fi

	for t in "$@"; do git -C "$r" tag "$t"; done
}

# expect ok|fail <args...> -- [expected_text]
expect_cmd() {
	want=$1
	text=$2
	shift 2
	if out=$(sh "$r/ci/release-version.sh" "$@" 2>&1); then got=ok; else got=fail; fi
	if [ "$got" = "$want" ] && { [ -z "$text" ] || printf '%s' "$out" | grep -q -F -- "$text"; }; then
		pass=$((pass + 1))
	else
		fail=$((fail + 1))
		printf 'FAIL: (%s): expected %s%s, got %s:\n%s\n' "$*" "$want" "${text:+ ($text)}" "$got" "$out"
	fi
}

expect_tag() {
	want=$1
	tag=$2
	text=${3:-}
	git -C "$r" tag "$tag" 2>/dev/null || true
	expect_cmd "$want" "$text" "$tag"
}

expect_file() {
	if [ "$2" = - ]; then
		if [ ! -e "$r/.release/$1" ]; then pass=$((pass + 1)); else
			fail=$((fail + 1)); printf 'FAIL: .release/%s exists ("%s"), expected none\n' "$1" "$(cat "$r/.release/$1")"; fi
	elif [ "$(cat "$r/.release/$1" 2>/dev/null)" = "$2" ]; then
		pass=$((pass + 1))
	else
		fail=$((fail + 1))
		printf 'FAIL: .release/%s is "%s", expected "%s"\n' "$1" "$(cat "$r/.release/$1" 2>/dev/null)" "$2"
	fi
}

# ---------------------------------------------------------------- 1. Official releases on main
BRANCH=main OTHER_BRANCH=rc repo 0.8.0
expect_tag ok v0.8.0 "release-version: 0.8.0 (tag=v0.8.0, channel=main, prerelease=false, latest=true)"
expect_file version 0.8.0
expect_file tag v0.8.0
expect_file channel main
expect_file prerelease false
expect_file is_latest true
expect_file qalum-server.tags "0.8.0,0.8,latest"

# Re-running the same tag is idempotent.
BRANCH=main repo 0.8.0 v0.8.0
expect_tag ok v0.8.0
expect_file is_latest true

# Patch release after v0.8.0.
BRANCH=main repo 0.8.1 v0.8.0
expect_tag ok v0.8.1
expect_file is_latest true
expect_file qalum-server.tags "0.8.1,0.8,latest"

# Backport patch v0.8.2 when v0.9.0 already exists MUST NOT steal :latest.
BRANCH=main repo 0.8.2 v0.8.0 v0.8.1 v0.9.0
expect_tag ok v0.8.2
expect_file is_latest false
expect_file qalum-server.tags "0.8.2,0.8"

# Patch without base vX.Y.0 fails.
BRANCH=main repo 0.8.1
expect_tag fail v0.8.1 "requires base official release v0.8.0"

# Patch regression fails.
BRANCH=main repo 0.8.1 v0.8.0 v0.8.2
expect_tag fail v0.8.1 "not above earlier bug-fix release v0.8.2"

# Minor version going back fails.
BRANCH=main repo 0.8.0 v0.9.0
expect_tag fail v0.8.0 "versions do not go back"

# Official tag on rc (not main) MUST fail.
BRANCH=rc OTHER_BRANCH=main repo 0.8.0
expect_tag fail v0.8.0 "MUST point to a commit on main"
expect_file version -

# Official tag on develop (not main) MUST fail.
BRANCH=develop OTHER_BRANCH=main repo 0.8.0
expect_tag fail v0.8.0 "MUST point to a commit on main"

# ---------------------------------------------------------------- 2. Prereleases on rc
BRANCH=rc OTHER_BRANCH=main repo 0.8.0-rc.1
expect_tag ok v0.8.0-rc.1 "channel=rc, prerelease=true, latest=false"
expect_file version 0.8.0-rc.1
expect_file tag v0.8.0-rc.1
expect_file channel rc
expect_file prerelease true
expect_file is_latest false
expect_file qalum-server.tags "0.8.0-rc.1,rc"

# Alpha -> Beta -> RC progression succeeds.
BRANCH=rc repo 0.8.0-alpha.1
expect_tag ok v0.8.0-alpha.1
BRANCH=rc repo 0.8.0-beta.1 v0.8.0-alpha.1
expect_tag ok v0.8.0-beta.1
BRANCH=rc repo 0.8.0-rc.1 v0.8.0-alpha.1 v0.8.0-beta.1
expect_tag ok v0.8.0-rc.1
BRANCH=rc repo 0.8.0-rc.2 v0.8.0-rc.1
expect_tag ok v0.8.0-rc.2

# Stage regression (beta after rc) fails.
BRANCH=rc repo 0.8.0-beta.2 v0.8.0-rc.1
expect_tag fail v0.8.0-beta.2 "cannot regress below higher prerelease stage v0.8.0-rc.1"

# Number regression (rc.1 after rc.2) fails.
BRANCH=rc repo 0.8.0-rc.1 v0.8.0-rc.2
expect_tag fail v0.8.0-rc.1 "not above earlier prerelease v0.8.0-rc.2"

# Prerelease after official v0.8.0 fails.
BRANCH=rc repo 0.8.0-rc.1 v0.8.0
expect_tag fail v0.8.0-rc.1 "already officially released"

# Prerelease on main (not rc) MUST fail.
BRANCH=main OTHER_BRANCH=rc repo 0.8.0-rc.1
expect_tag fail v0.8.0-rc.1 "MUST point to a commit on rc"

# Prerelease on develop (not rc) MUST fail.
BRANCH=develop OTHER_BRANCH=rc repo 0.8.0-rc.1
expect_tag fail v0.8.0-rc.1 "MUST point to a commit on rc"

# Patch prerelease v0.8.1-rc.1 allowed once v0.8.0 exists.
BRANCH=rc repo 0.8.1-rc.1 v0.8.0
expect_tag ok v0.8.1-rc.1

# ---------------------------------------------------------------- 3. Exact source version check (all 6 files)
BRANCH=main repo 0.8.0-dev
expect_tag fail v0.8.0 "says 'v0.8.0-dev', expected 'v0.8.0'"
expect_file version -

CLI_VER=v0.9.0 BRANCH=main repo 0.8.0
expect_tag fail v0.8.0 "internal/cli/commands/root.go says 'v0.9.0'"

COMPOSE_VER=v0.9.0 BRANCH=main repo 0.8.0
expect_tag fail v0.8.0 "cmd/qalum-compose/main.go says 'v0.9.0'"

SERVER_VER=v0.9.0 BRANCH=main repo 0.8.0
expect_tag fail v0.8.0 "cmd/qalum-server/main.go says 'v0.9.0'"

DESKTOP_VER=0.9.0 BRANCH=main repo 0.8.0
expect_tag fail v0.8.0 "desktop/Directory.Build.props says '0.9.0'"

CSPROJ_OVERRIDE=v0.8.0 BRANCH=main repo 0.8.0
expect_tag fail v0.8.0 "must not hardcode <Version> or <InformationalVersion>"

CONSOLE_VER=0.8.0-dev BRANCH=main repo 0.8.0
expect_tag fail v0.8.0 "web/console/package.json says '0.8.0-dev'"

DOCS_VER=0.9.0 BRANCH=main repo 0.8.0
expect_tag fail v0.8.0 "docs/website/package.json says '0.9.0'"

# ---------------------------------------------------------------- 4. Rejected non-Go-SemVer tags
BRANCH=main repo 0.8.0
expect_tag fail 0.8.0 "not a valid Go SemVer release tag"
expect_tag fail 0.8 "not a valid Go SemVer release tag"
expect_tag fail v0.8 "not a valid Go SemVer release tag"
expect_tag fail v0.08.0 "not a valid Go SemVer release tag"
expect_tag fail v0.8.0-rc.0 "not a valid Go SemVer release tag"
expect_tag fail v0.8.0-dev "not a valid Go SemVer release tag"
expect_tag fail cli/v0.8.0 "not a valid Go SemVer release tag"

# ---------------------------------------------------------------- 5. --check-branch PR pre-flight
BRANCH=main repo 0.8.0
expect_cmd ok "branch main source versions verified" --check-branch main

BRANCH=main repo 0.8.0-dev
expect_cmd fail "only accepts official SemVer" --check-branch main

BRANCH=main repo 0.8.0-rc.1
expect_cmd fail "only accepts official SemVer" --check-branch main

BRANCH=rc repo 0.8.0-rc.1
expect_cmd ok "branch rc source versions verified" --check-branch rc

BRANCH=rc repo 0.8.0
expect_cmd fail "only accepts prerelease SemVer" --check-branch rc

BRANCH=rc repo 0.8.0-dev
expect_cmd fail "only accepts prerelease SemVer" --check-branch rc

# develop allows mismatched / dev versions freely.
CLI_VER=v0.8.0-dev DOCS_VER=0.8.0 BRANCH=develop repo 0.8.0-dev
expect_cmd ok "no version restriction" --check-branch develop

# ---------------------------------------------------------------- 6. --develop release mode
CLI_VER=v0.8.0-dev DOCS_VER=0.8.0 BRANCH=develop repo 0.8.0-dev
expect_cmd ok "channel=develop, prerelease=true, latest=false" --develop
expect_file tag dev
expect_file channel develop
expect_file prerelease true
expect_file is_latest false

# Even non-SemVer dev string in root.go falls back safely to 0.0.0-dev.<sha>.
CLI_VER=experimental BRANCH=develop repo 0.8.0-dev
expect_cmd ok "release-version: 0.0.0-dev." --develop

# Explicit develop version override.
BRANCH=develop repo 0.8.0-dev
expect_cmd ok "release-version: 0.8.0-dev.42" --develop v0.8.0-dev.42
expect_file version 0.8.0-dev.42

echo "release-version scenarios: $pass passed, $fail failed"
[ "$fail" -eq 0 ]
