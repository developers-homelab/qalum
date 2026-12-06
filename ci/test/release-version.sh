#!/bin/sh
# Scenarios of ci/release-version.sh (docs/RELEASING.md): which tags are accepted, which are refused and why.
#
#   sh ci/test/release-version.sh
#
# Every scenario runs in a throwaway repository under /tmp that holds only the files the script reads; no tag is
# ever created in the real repository.
set -eu

script=$(cd "$(dirname "$0")/.." && pwd)/release-version.sh
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
pass=0
fail=0

# A repository whose sources say `var version = "$1"` (cli) and "$2" (server), "-" for no such file, with the tags
# $3.. already present. The compose plugin and Desktop csproj say what the cli does, or $COMPOSE / $DESKTOP when set.
repo() {
	r="$work/r$((pass + fail))"
	mkdir -p "$r/ci" "$r/internal/cli/commands" "$r/cmd/qalum-server" "$r/cmd/qalum-compose" "$r/desktop/src/Qalum.Desktop"
	cp "$script" "$r/ci/release-version.sh"
	[ "$1" = - ] || printf 'package commands\n\nvar version = "%s"\n' "$1" > "$r/internal/cli/commands/root.go"
	compose=${COMPOSE:-$1}
	[ "$compose" = - ] || printf 'package main\n\nvar version = "%s"\n' "$compose" > "$r/cmd/qalum-compose/main.go"
	[ "$2" = - ] || printf 'package main\n\nvar version = "%s"\n' "$2" > "$r/cmd/qalum-server/main.go"
	desktop=${DESKTOP:-$1}
	[ "$desktop" = - ] || printf '<Project><PropertyGroup><InformationalVersion>%s</InformationalVersion></PropertyGroup></Project>\n' "$desktop" > "$r/desktop/src/Qalum.Desktop/Qalum.Desktop.csproj"
	shift 2
	git -C "$r" init -q
	git -C "$r" -c user.name=t -c user.email=t@t add -A
	git -C "$r" -c user.name=t -c user.email=t@t commit -q -m t
	for t in "$@"; do git -C "$r" tag "$t"; done
}

# expect ok|fail <tag> [text the output must contain]
expect() {
	want=$1 tag=$2 text=${3:-}
	git -C "$r" tag "$tag" 2>/dev/null || true
	if out=$(sh "$r/ci/release-version.sh" "$tag" 2>&1); then got=ok; else got=fail; fi
	if [ "$got" = "$want" ] && { [ -z "$text" ] || printf '%s' "$out" | grep -q -F -- "$text"; }; then
		pass=$((pass + 1))
	else
		fail=$((fail + 1))
		printf 'FAIL: %s: expected %s%s, got %s:\n%s\n' "$tag" "$want" "${text:+ ($text)}" "$got" "$out"
	fi
}

# expect_file <file under .release> <content>, or - for "no such file"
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

# Releases.
repo v0.1.0-dev v0.1.0-dev
expect ok 0.1 "release-version: qalum and qalum-server 0.1.0 (tag 0.1)"
expect_file version 0.1.0
expect_file qalum-server.tags 0.1.0,0.1
repo v0.1.0-dev v0.1.0-dev
expect ok 0.1.0
expect_file qalum-server.tags 0.1.0
repo v1.0.0-dev v1.0.0-dev
expect ok 1.0 "qalum-server image: 1.0.0,1.0"
repo v1.0.0-dev v1.0.0-dev 1.0
expect fail 1.0.0 "already released"
repo v0.1.0-dev v0.1.0-dev 0.1.0
expect fail 0.1 "already released"
repo v0.1.0-dev v0.1.0-dev 0.2
expect fail 0.1 "do not go back"
# Every source is checked, and a refused tag writes nothing.
repo v0.1.0-dev v0.2.0-dev
expect fail 0.1 "cmd/qalum-server/main.go says 'v0.2.0-dev'; every source must say 'v0.1.0-dev'"
expect_file version -
expect_file qalum-server.tags -
repo v0.2.0-dev v0.1.0-dev
expect fail 0.1 "internal/cli/commands/root.go says 'v0.2.0-dev'"
repo v0.1.0-dev -
expect fail 0.1 "cmd/qalum-server/main.go says '<none>'"
repo - v0.1.0-dev
expect fail 0.1 "internal/cli/commands/root.go says '<none>'"
# The compose plugin and Desktop share the CLI's version: their sources are checked too.
COMPOSE=v0.2.0-dev repo v0.1.0-dev v0.1.0-dev
expect fail 0.1 "cmd/qalum-compose/main.go says 'v0.2.0-dev'; every source must say 'v0.1.0-dev'"
expect_file version -
COMPOSE=- repo v0.1.0-dev v0.1.0-dev
expect fail 0.1 "cmd/qalum-compose/main.go says '<none>'"
DESKTOP=v0.2.0-dev repo v0.1.0-dev v0.1.0-dev
expect fail 0.1 "desktop/src/Qalum.Desktop/Qalum.Desktop.csproj says 'v0.2.0-dev'; every source must say 'v0.1.0-dev'"
expect_file version -
DESKTOP=- repo v0.1.0-dev v0.1.0-dev
expect fail 0.1 "desktop/src/Qalum.Desktop/Qalum.Desktop.csproj says '<none>'"
repo v0.1.0 v0.1.0-dev
expect fail 0.1 "says 'v0.1.0'; every source must say 'v0.1.0-dev'"
# The v-prefixed tags from before these rules are not releases.
repo v0.2.0-dev v0.2.0-dev v0.1
expect ok 0.2
# A re-run: the tag being built is already there.
repo v0.2.0-dev v0.2.0-dev 0.1 0.2
expect ok 0.2

# Betas.
repo v0.2.0-dev v0.2.0-dev 0.1
expect ok 0.2.0-beta.1 "qalum-server image: 0.2.0-beta.1"
expect_file version 0.2.0-beta.1
expect_file qalum-server.tags 0.2.0-beta.1
repo v0.2.0-dev v0.2.0-dev 0.2.0-beta.3
expect ok 0.2.0-beta.4
repo v0.2.0-dev v0.2.0-dev 0.2.0-beta.3
expect fail 0.2.0-beta.2 "not above the earlier beta 3"
repo v0.2.0-dev v0.2.0-dev 0.2.0
expect fail 0.2.0-beta.1 "already released"
repo v0.2.0-dev v0.2.0-dev 0.3
expect fail 0.2.0-beta.1 "do not go back"
repo v0.2.0-dev v0.3.0-dev
expect fail 0.2.0-beta.1 "cmd/qalum-server/main.go says 'v0.3.0-dev'; every source must say 'v0.2.0-dev'"
repo v0.2.0-dev v0.2.0-dev 0.2.0-beta.1
expect ok 0.2 "qalum-server image: 0.2.0,0.2"

# Bug fixes: all parts move to the fix's version.
repo v0.1.1-dev v0.1.1-dev 0.1
expect ok 0.1.1 "release-version: qalum and qalum-server 0.1.1 (tag 0.1.1)"
expect_file version 0.1.1
expect_file qalum-server.tags 0.1.1
repo v0.1.3-dev v0.1.3-dev 0.1.0 0.1.2
expect ok 0.1.3 "qalum-server image: 0.1.3"
repo v0.1.2-dev v0.1.2-dev 0.1 0.2 0.1.1
expect ok 0.1.2
repo v0.1.1-dev v0.1.1-dev
expect fail 0.1.1 "needs the release 0.1"
repo v0.1.1-dev v0.1.1-dev 0.1 0.1.2
expect fail 0.1.1 "not above the earlier bug fix 0.1.2"
repo v0.1.1-dev v0.1.0-dev 0.1
expect fail 0.1.1 "cmd/qalum-server/main.go says 'v0.1.0-dev'; every source must say 'v0.1.1-dev'"
repo v0.1.0-dev v0.1.1-dev 0.1
expect fail 0.1.1 "internal/cli/commands/root.go says 'v0.1.0-dev'; every source must say 'v0.1.1-dev'"

# Not release tags: a part prefix included, since all parts always share one version.
repo v0.1.0-dev v0.1.0-dev 0.1
expect fail cli/0.1.1 "no part prefix"
expect fail server/0.1.1 "is not a release tag"
expect fail server/0.1.0 "is not a release tag"
expect fail cli/0.2 "is not a release tag"
repo v0.1.0-dev v0.1.0-dev
expect fail v0.1.0 "is not a release tag"
expect fail v0.1 "is not a release tag"
expect fail 0.01 "is not a release tag"
expect fail 0.1.0-rc.1 "is not a release tag"
expect fail 0.1.0-beta.0 "is not a release tag"
expect fail 0.1.1-beta.1 "is not a release tag"
expect fail cli/v0.1.1 "is not a release tag"
expect fail qalum-0.1.0 "is not a release tag"

echo "release-version scenarios: $pass passed, $fail failed"
[ "$fail" -eq 0 ]
