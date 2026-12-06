#!/bin/sh
# Synchronize or inspect qalum's version across all 6 source-of-truth files (docs/RELEASING.md).
#
# Usage:
#   sh ci/bump-version.sh <version>    Set all components to <version> (e.g. 0.8.0-rc.1, 0.8.0, 0.9.0-dev)
#   sh ci/bump-version.sh --check      Show all 6 versions and exit non-zero if they disagree
#
# Leading 'v' is optional (v0.8.0 and 0.8.0 produce the exact same update):
#   Go sources (v<ver>)     internal/cli/commands/root.go
#                           cmd/qalum-compose/main.go
#                           cmd/qalum-server/main.go
#   Desktop (<ver>)         desktop/Directory.Build.props
#   Web Console (<ver>)     web/console/package.json (+ package-lock.json header)
#   Docs Website (<ver>)    docs/website/package.json (+ package-lock.json header)
set -eu

die() { printf 'bump-version: %s\n' "$*" >&2; exit 1; }

root=$(cd "$(dirname "$0")/.." && pwd)
go_sources="internal/cli/commands/root.go cmd/qalum-compose/main.go cmd/qalum-server/main.go"
desktop_props="desktop/Directory.Build.props"
json_pkgs="web/console/package.json docs/website/package.json"
json_locks="web/console/package-lock.json docs/website/package-lock.json"

read_go() { sed -n 's/^var version = "\(.*\)"$/\1/p' "$root/$1" | head -n 1; }
read_props() { sed -n 's/.*<Version[^>]*>\([^<]*\)<\/Version>.*/\1/p' "$root/$desktop_props" | head -n 1; }
read_json() { sed -n 's/^[[:space:]]*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$root/$1" | head -n 1; }

if [ "${1:-}" = "--check" ]; then
	[ $# -eq 1 ] || die "usage: $0 --check"
	first=""
	mismatch=0
	for f in $go_sources; do
		v=$(read_go "$f")
		printf '  %-38s %s\n' "$f" "${v:-<none>}"
		norm=${v#v}
		[ -n "$first" ] || first=$norm
		[ "$norm" = "$first" ] || mismatch=1
	done
	v=$(read_props)
	printf '  %-38s %s\n' "$desktop_props" "${v:-<none>}"
	[ "$v" = "$first" ] || mismatch=1
	for f in $json_pkgs; do
		v=$(read_json "$f")
		printf '  %-38s %s\n' "$f" "${v:-<none>}"
		[ "$v" = "$first" ] || mismatch=1
	done
	if [ "$mismatch" -ne 0 ]; then
		die "versions are not aligned across all 6 source files"
	fi
	printf 'bump-version: all 6 source files aligned at %s\n' "$first"
	exit 0
fi

[ $# -eq 1 ] || die "usage: $0 <version> | --check"
ver=${1#v}
printf '%s\n' "$ver" | grep -Eq '^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?$' ||
	die "invalid version '$1': expected SemVer X.Y.Z or X.Y.Z-<prerelease> (optional leading v)"

replace_in_file() {
	file=$1
	awk_prog=$2
	tmp="${file}.tmp.$$"
	awk -v ver="$ver" "$awk_prog" "$file" > "$tmp"
	mv -f "$tmp" "$file"
}

for f in $go_sources; do
	replace_in_file "$root/$f" '
		!done && /^var version = ".*"$/ {
			print "var version = \"v" ver "\""
			done = 1
			next
		}
		{ print }
		END { if (!done) exit 2 }
	' || die "failed to update $f"
done

replace_in_file "$root/$desktop_props" '
	!done && /<Version[^>]*>[^<]*<\/Version>/ {
		pos = index($0, "<Version")
		tail = substr($0, pos + 8)
		gt = index(tail, ">")
		attrs = substr(tail, 1, gt - 1)
		sub(/<Version[^>]*>[^<]*<\/Version>/, "<Version" attrs ">" ver "</Version>")
		done = 1
	}
	{ print }
	END { if (!done) exit 2 }
' || die "failed to update $desktop_props"

for f in $json_pkgs; do
	replace_in_file "$root/$f" '
		!done && /^[[:space:]]*"version"[[:space:]]*:/ {
			sub(/"version"[[:space:]]*:[[:space:]]*"[^"]*"/, "\"version\": \"" ver "\"")
			done = 1
		}
		{ print }
		END { if (!done) exit 2 }
	' || die "failed to update $f"
done

for f in $json_locks; do
	[ -f "$root/$f" ] || continue
	replace_in_file "$root/$f" '
		count < 2 && /^[[:space:]]*"version"[[:space:]]*:/ {
			sub(/"version"[[:space:]]*:[[:space:]]*"[^"]*"/, "\"version\": \"" ver "\"")
			count++
		}
		{ print }
		END { if (count < 1) exit 2 }
	' || die "failed to update $f"
done

printf 'bump-version: updated all components to %s (Go: v%s)\n' "$ver" "$ver"
sh "$0" --check
