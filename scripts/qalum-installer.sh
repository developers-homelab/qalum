#!/bin/sh
# Installs, upgrades or uninstalls qalum and its plugins (Qalum Desktop, compose) on Linux and macOS from the
# GitHub Releases of developers-homelab/qalum. Windows uses qalum-installer.ps1 next to this file.
#
#   sh qalum-installer.sh --plugins desktop | --no-plugins [--version <X.Y[.Z]>] [--no-completion]
#   sh qalum-installer.sh --uninstall desktop
#   sh qalum-installer.sh --uninstall --all [--force]
#
#   --version            the release to install: v0.8.0, 0.8.0, v0.8.1 or v0.8.0-rc.1 (a leading v is optional).
#                        Without it, the latest non-prerelease GitHub Release.
#   --no-completion      do not set up tab completion afterwards.
#   --plugins <names>    the plugins to install or upgrade with the CLI: desktop, compose (several: comma-separated).
#   --no-plugins         install or upgrade the CLI only; plugins already installed are left as they are.
#   --uninstall [names]  uninstall the plugins named; the CLI, its daemon and the configuration stay.
#   --all                with --uninstall: every plugin and the qalum CLI.
#   --force              with --uninstall --all: do not ask; stop a running daemon. Needed when not interactive.
#   --interactive        ask even when stdin is not a terminal (answers are read as lines from stdin), like the CLI.
#   --no-interactive     never ask, like the CLI: what is missing is an error (exit code 2).
#   --autostart-dry-run  run `qalum daemon autostart enable --dry-run` (with --uninstall --all: `disable --dry-run`)
#                        instead: show the boot entry, register or remove nothing. For tests.
#
# Which plugins: --plugins or --no-plugins (with --uninstall: the names after it). Without them, qalum asks the way
# the CLI does (docs/design/DESIGN.qalum-cli.md CD-030..CD-032), in this order: --no-interactive / --interactive,
# QALUM_NO_INTERACTIVE (1 or true), "interactive": false in the qalum config (QALUM_CONFIG_HOME or ~/.qalum), and
# whether stdin is a terminal. Interactive, it shows a numbered menu with the installed plugins marked. Not interactive,
# it stops with exit code 2 and says what is missing; it never picks a default. Piped into sh (curl ... | sh), stdin
# is the script, so name them: curl ... | sh -s -- --plugins desktop.
#
# The repository is public on GitHub, so no sign-in is required. Set GITHUB_TOKEN to raise the GitHub API rate limit.
# Uninstalling needs no network access.
#
# The qalum CLI is always installed or upgraded. Where it goes:
#   - a qalum already on PATH (or in /usr/local/bin or ~/.local/bin) is upgraded where it is, after checking
#     that it is the qalum CLI; a symlink is followed to the file it points to;
#   - otherwise /usr/local/bin/qalum, with sudo when that directory is not writable; without sudo,
#     ~/.local/bin/qalum.
# Every download is checked against the release's SHA256SUMS before anything is replaced, and the CLI must say
# "qalum v<version>".
#
# Afterwards it runs, as the user running the script (never with sudo), `qalum completion install`, which sets up
# tab completion for the shell in $SHELL and, run again on an upgrade, refreshes it (not as root: that would set it up
# in root's home), and `qalum daemon autostart enable`, so the daemon starts when the machine starts. What qalum
# cannot do itself (lingering on Linux, the root steps on macOS) it prints as commands. When it fails the script says
# so and finishes the other steps.
#
# Plugins (the release assets are qalum-desktop-<version>-<linux|darwin>-<x64|arm64>.tar.gz and
# qalum-compose-<version>-<linux|darwin>-<x64|arm64>):
#   desktop  Qalum Desktop, the CLI plugin qalum-desktop, in the cli-plugins directory next to the CLI
#            (<CLI directory>/cli-plugins/qalum-desktop, with sudo when the CLI's directory needs it), where
#            `qalum desktop` finds it. Linux, run as the user who will use it (not as root): the executable there
#            and the launcher ~/.local/share/applications/qalum-desktop.desktop (XDG_DATA_HOME is honoured).
#            macOS: /Applications/Qalum Desktop.app, and in cli-plugins a symlink to its executable.
#            Refused while that Desktop is running.
#   compose  The compose plugin, qalum-compose, in the same cli-plugins directory, where `qalum compose` finds
#            it; it must say the release's version. Refused while a qalum compose command runs from there.
#
# --uninstall --all removes every plugin and the CLI: it turns off starting the daemon at boot, stops a running
# daemon, removes tab completion and the CLI. Interactive, it asks first; not interactive, it needs --force (CD-032).
# The configuration (keys, servers, connections) is never removed.
#
# A script cannot change the PATH of the shell that started it. /usr/local/bin is normally on PATH already; for
# ~/.local/bin the script says how to add it.
#
# Environment (for a fork or mirror; the defaults point at developers-homelab/qalum on GitHub):
#   QALUM_INSTALL_REPO         owner/repository (default: developers-homelab/qalum)
#   QALUM_INSTALL_GITHUB_API   GitHub REST API base URL (default: https://api.github.com)
#   QALUM_INSTALL_GITHUB_BASE  GitHub web base URL for release downloads (default: https://github.com)
#   GITHUB_TOKEN               optional token sent to the GitHub API to avoid anonymous rate limits
set -eu

GITHUB_API=${QALUM_INSTALL_GITHUB_API:-https://api.github.com}
GITHUB_API=${GITHUB_API%/}
GITHUB_BASE=${QALUM_INSTALL_GITHUB_BASE:-https://github.com}
GITHUB_BASE=${GITHUB_BASE%/}
REPO=${QALUM_INSTALL_REPO:-developers-homelab/qalum}
SELF='sh qalum-installer.sh'

say() { printf '%s\n' "$*" >&2; }
die() { printf 'install: %s\n' "$*" >&2; exit 1; }

# CD-031 / CD-032: a usage problem ends the script with exit code 2, before anything is changed. The examples follow
# the message.
usage_error() {
	printf '\342\234\227 %s\n' "$1" >&2
	shift
	if [ $# -gt 0 ]; then
		printf '\n' >&2
		for e in "$@"; do printf '  %s\n' "$e" >&2; done
	fi
	exit 2
}

usage() {
	cat >&2 <<'EOF'
usage: sh qalum-installer.sh --plugins desktop | --no-plugins [--version <X.Y[.Z]>]
                             [--no-completion]
       sh qalum-installer.sh --uninstall desktop
       sh qalum-installer.sh --uninstall --all [--force]

  --version            the release to install: v0.8.0, 0.8.1 or v0.8.0-rc.1 (leading v optional).
                       Without it, the latest non-prerelease GitHub Release.
  --no-completion      do not set up tab completion afterwards.
  --plugins <names>    plugins to install or upgrade with the CLI: desktop, compose.
  --no-plugins         install or upgrade the CLI only.
  --uninstall [names]  uninstall the plugins named (the CLI stays).
  --all                with --uninstall: every plugin and the qalum CLI.
  --force              with --uninstall --all: do not ask (needed when not
                       interactive).
  --interactive        ask even when stdin is not a terminal.
  --no-interactive     never ask; what is missing is an error (exit code 2).
  --autostart-dry-run  `daemon autostart enable|disable --dry-run` instead.

Without --plugins or --no-plugins it asks, or stops with exit code 2 when it
cannot ask (not a terminal, --no-interactive, QALUM_NO_INTERACTIVE, or
"interactive": false in the qalum config).
EOF
	exit "${1:-0}"
}

want=
target=
no_completion=
plugins_given=
no_plugins=
uninstall=
all=
force=
flag_interactive=
autostart_dry_run=
names=
while [ $# -gt 0 ]; do
	case $1 in
		--version) [ $# -ge 2 ] || die "--version needs a value, e.g. --version 0.8.0"; want=$2; shift 2 ;;
		--version=*) want=${1#--version=}; shift ;;
		--no-completion) no_completion=1; shift ;;
		--plugins) [ $# -ge 2 ] || usage_error "--plugins needs a value" "$SELF --plugins desktop"; plugins_given=1; names="$names $2"; shift 2 ;;
		--plugins=*) plugins_given=1; names="$names ${1#--plugins=}"; shift ;;
		--no-plugins) no_plugins=1; shift ;;
		--uninstall) uninstall=1; shift ;;
		--all) all=1; shift ;;
		--force) force=1; shift ;;
		--interactive) [ -n "$flag_interactive" ] || flag_interactive=true; shift ;;
		--no-interactive) flag_interactive=false; shift ;;
		--autostart-dry-run) autostart_dry_run=1; shift ;;
		-h|--help) usage 0 ;;
		-*) die "unknown argument '$1' (see --help)" ;;
		*) [ -n "$uninstall" ] || die "unknown argument '$1' (see --help)"; names="$names $1"; shift ;;
	esac
done

# ---------------------------------------------------------------- the platform
case $(uname -s) in
	Linux) os=linux ;;
	Darwin) os=darwin ;;
	MINGW*|MSYS*|CYGWIN*) die "this is Windows: run 'powershell -ExecutionPolicy Bypass -File qalum-installer.ps1' instead" ;;
	*) die "unsupported system '$(uname -s)': releases exist for Linux, macOS and Windows" ;;
esac
case $(uname -m) in
	x86_64|amd64) arch=x64 ;;
	aarch64|arm64) arch=arm64 ;;
	*) die "unsupported CPU '$(uname -m)': releases exist for x64 and arm64" ;;
esac
# A shell running under Rosetta reports x86_64 on Apple silicon; install the native build.
if [ "$os" = darwin ] && [ "$arch" = x64 ] && [ "$(sysctl -n sysctl.proc_translated 2>/dev/null || echo 0)" = 1 ]; then
	arch=arm64
fi
platform=$os-$arch

# ---------------------------------------------------------------- plugins
# One function per plugin answers what the menu shows, the release asset, and how it is found, installed and
# removed: plugin_<name> <title|summary|asset VERSION|where|running|check|install ARCHIVE VERSION|remove>,
# where check fails (exit 1) when this user cannot install or remove the plugin here.
# A new plugin is one more function and its name in PLUGINS.
PLUGINS='desktop compose'

# Plugins are programs that come with the CLI: the CLI looks for them in <directory of its executable>/cli-plugins
# (links resolved), so they go there, next to the CLI this script installs or upgrades. Before the CLI's place is
# settled below ($target), it is where that will be: the qalum found (resolved), else /usr/local/bin when this user
# can write there (with sudo if need be), else ~/.local/bin.
cli_dir() {
	if [ -n "$target" ]; then dirname "$target"; return; fi
	f=$(find_cli)
	if [ -n "$f" ]; then dirname "$(resolve "$f")"; return; fi
	if (sudo_for /usr/local/bin); then printf '/usr/local/bin\n'; else printf '%s/.local/bin\n' "$HOME"; fi
}

# Sets where Desktop is: plugins_dir/qalum-desktop is the plugin the CLI runs (`qalum desktop`). On Linux that is
# the executable, with a launcher for the user's desktop menu. On macOS it is a symlink to the executable inside
# /Applications/Qalum Desktop.app, where Finder, Launchpad and Spotlight look for applications.
desktop_paths() {
	plugins_dir=$(cli_dir)/cli-plugins
	desktop_plugin=$plugins_dir/qalum-desktop
	if [ "$os" = linux ]; then
		desktop_exe=$desktop_plugin
		desktop_launcher=${XDG_DATA_HOME:-$HOME/.local/share}/applications/qalum-desktop.desktop
		desktop_bundle=
	else
		desktop_bundle='/Applications/Qalum Desktop.app'
		desktop_exe=$desktop_bundle/Contents/MacOS/qalum-desktop
		desktop_launcher=
	fi
}

# Prints the PIDs running that executable.
pids_of() {
	if [ -d /proc/self ]; then
		for link in /proc/[0-9]*/exe; do
			if [ "$(readlink "$link" 2>/dev/null || true)" = "$1" ]; then
				p=${link#/proc/}
				printf '%s\n' "${p%/exe}"
			fi
		done
	else
		ps -axo pid=,command= 2>/dev/null | grep -F -- "$1" | grep -v grep | awk '{ print $1 }'
	fi
}

# The new file takes the plugin's name by a rename: a Desktop started since the check keeps its file, and a failed
# copy leaves the old one.
desktop_put() {
	$PSUDO mkdir -p "$plugins_dir"
	$PSUDO cp "$1" "$plugins_dir/.qalum-desktop.incoming.$$"
	$PSUDO chmod 755 "$plugins_dir/.qalum-desktop.incoming.$$"
	$PSUDO mv -f "$plugins_dir/.qalum-desktop.incoming.$$" "$2"
}

desktop_install() {
	unpacked=$tmp/desktop
	rm -rf "$unpacked"
	mkdir -p "$unpacked"
	tar -xzf "$1" -C "$unpacked" || die "could not unpack $(basename "$1"); Qalum Desktop was not installed"
	if [ "$os" = linux ]; then
		found=$(find "$unpacked" -type f -name qalum-desktop)
		[ -n "$found" ] && [ "$(printf '%s\n' "$found" | wc -l)" -eq 1 ] ||
			die "$(basename "$1") does not hold one qalum-desktop; Qalum Desktop was not installed"
		desktop_put "$found" "$desktop_plugin"
		mkdir -p "$(dirname "$desktop_launcher")"
		# Escape what has a meaning inside the quoted Exec argument of a desktop entry.
		escaped=$(printf '%s' "$desktop_exe" | sed 's/[\\`"$]/\\&/g; s/%/%%/g')
		printf '[Desktop Entry]\nType=Application\nName=Qalum Desktop\nComment=Qalum tunnels, servers and Remote\nExec="%s"\nTerminal=false\nCategories=Development;Network;\n' \
			"$escaped" >"$desktop_launcher"
		say "Qalum Desktop v$2 is installed: $desktop_plugin (launcher: $desktop_launcher; in a terminal: qalum desktop)"
	else
		found=$(find "$unpacked" -type d -name 'Qalum Desktop.app' | head -n 1)
		[ -n "$found" ] && [ -f "$found/Contents/MacOS/qalum-desktop" ] ||
			die "$(basename "$1") does not hold Qalum Desktop.app; Qalum Desktop was not installed"
		staging="$desktop_bundle.incoming.$$"
		previous="$desktop_bundle.previous.$$"
		$DSUDO rm -rf "$staging"
		$DSUDO cp -R "$found" "$staging"
		$DSUDO chmod 755 "$staging/Contents/MacOS/qalum-desktop"
		if [ -e "$desktop_bundle" ]; then
			$DSUDO mv "$desktop_bundle" "$previous"
			$DSUDO mv "$staging" "$desktop_bundle"
			$DSUDO rm -rf "$previous"
		else
			$DSUDO mv "$staging" "$desktop_bundle"
		fi
		$PSUDO mkdir -p "$plugins_dir"
		$PSUDO ln -sfn "$desktop_exe" "$desktop_plugin"
		say "Qalum Desktop v$2 is installed: $desktop_bundle (in a terminal: qalum desktop, through $desktop_plugin)"
	fi
}

desktop_remove() {
	if [ "$os" = linux ]; then
		# Only our launcher: one that opens this Desktop.
		if [ -f "$desktop_launcher" ] && grep -F -q -- "$desktop_exe" "$desktop_launcher"; then rm -f "$desktop_launcher"; fi
		$PSUDO rm -f "$desktop_plugin" "$plugins_dir"/.qalum-desktop.incoming.*
	else
		# Only our link: one to this Desktop.
		if [ -L "$desktop_plugin" ] && [ "$(readlink "$desktop_plugin")" = "$desktop_exe" ]; then $PSUDO rm -f "$desktop_plugin"; fi
		$DSUDO rm -rf "$desktop_bundle"
	fi
	if [ -d "$plugins_dir" ]; then
		$PSUDO rmdir "$plugins_dir" 2>/dev/null || say "$plugins_dir is kept: other plugins are left in it."
	fi
	say "Qalum Desktop is uninstalled (${desktop_bundle:-$desktop_plugin})."
}

plugin_desktop() {
	desktop_paths
	case $1 in
		title) printf 'Qalum Desktop\n' ;;
		summary) printf 'the desktop app for tunnels, servers, keys and Remote\n' ;;
		asset) printf 'qalum-desktop-%s-%s.tar.gz\n' "$2" "$platform" ;;
		where) printf '%s\n' "$desktop_plugin" ;;
		running)
			pids_of "$desktop_exe"
			[ "$desktop_plugin" = "$desktop_exe" ] || pids_of "$desktop_plugin"
			;;
		check) desktop_writable ;;
		install) desktop_install "$2" "$3" ;;
		remove) desktop_remove ;;
	esac
}

# The compose plugin is one executable: plugins_dir/qalum-compose, the program `qalum compose` runs.
compose_paths() {
	plugins_dir=$(cli_dir)/cli-plugins
	compose_plugin=$plugins_dir/qalum-compose
}

# Like the CLI, the plugin must say the release it came from: its metadata (the command the CLI runs to list plugins,
# CD-129) carries the version.
compose_install() {
	chmod 755 "$1"
	said=$("$1" qalum-cli-plugin-metadata 2>/dev/null | sed -n 's/.*"Version":"\([^"]*\)".*/\1/p')
	[ "$said" = "$2" ] || die "the downloaded qalum compose says version '$said', not '$2'; qalum compose was not installed"
	$PSUDO mkdir -p "$plugins_dir"
	$PSUDO cp "$1" "$plugins_dir/.qalum-compose.incoming.$$"
	$PSUDO chmod 755 "$plugins_dir/.qalum-compose.incoming.$$"
	$PSUDO mv -f "$plugins_dir/.qalum-compose.incoming.$$" "$compose_plugin"
	say "qalum compose v$2 is installed: $compose_plugin (in a terminal: qalum compose up)"
}

# Removes only what compose_install put there; cli-plugins goes when nothing else is left in it.
compose_remove() {
	$PSUDO rm -f "$compose_plugin" "$plugins_dir"/.qalum-compose.incoming.*
	if [ -d "$plugins_dir" ]; then
		$PSUDO rmdir "$plugins_dir" 2>/dev/null || say "$plugins_dir is kept: other plugins are left in it."
	fi
	say "qalum compose is uninstalled ($compose_plugin)."
}

plugin_compose() {
	compose_paths
	case $1 in
		title) printf 'qalum compose\n' ;;
		summary) printf 'opens the connections a qalum-compose.yaml describes\n' ;;
		asset) printf 'qalum-compose-%s-%s\n' "$2" "$platform" ;;
		where) printf '%s\n' "$compose_plugin" ;;
		running) pids_of "$compose_plugin" ;;
		check) plugins_writable ;;
		install) compose_install "$2" "$3" ;;
		remove) compose_remove ;;
	esac
}

plugin() { n=$1; shift; "plugin_$n" "$@"; }
installed() { [ -f "$(plugin "$1" where)" ]; }
installed_plugins() { for p in $PLUGINS; do if installed "$p"; then printf '%s ' "$p"; fi; done; }
contains() { case " $1 " in *" $2 "*) return 0 ;; esac; return 1; }

# The names given, split on commas and spaces, lower case, each once; an unknown one is a usage error.
chosen=
for n in $(printf '%s' "$names" | tr ',' ' ' | tr '[:upper:]' '[:lower:]'); do
	contains "$PLUGINS" "$n" || usage_error "unknown plugin '$n' (plugins: $PLUGINS)" "$SELF --plugins desktop"
	contains "$chosen" "$n" || chosen="$chosen $n"
done
chosen=${chosen# }

[ -z "$all" ] || [ -n "$uninstall" ] || usage_error "--all goes with --uninstall" "$SELF --uninstall --all"
[ -z "$plugins_given" ] || [ -z "$no_plugins" ] || usage_error "--plugins and --no-plugins exclude each other" "$SELF --plugins desktop" "$SELF --no-plugins"
[ -z "$uninstall" ] || [ -z "$no_plugins" ] || usage_error "--no-plugins is for installing; --uninstall names the plugins to remove" "$SELF --uninstall desktop"
[ -z "$all" ] || [ -z "$chosen" ] || usage_error "--all removes every plugin; name none with it" "$SELF --uninstall --all"

# ---------------------------------------------------------------- interactivity (CD-030)
# The first that applies decides: the flags, QALUM_NO_INTERACTIVE, "interactive": false in the qalum config (an
# unreadable config is skipped), and last whether stdin is a terminal.
can_ask() {
	case $flag_interactive in false) return 1 ;; true) return 0 ;; esac
	case ${QALUM_NO_INTERACTIVE:-} in 1|true) return 1 ;; esac
	if tr -d ' \t\r\n' 2>/dev/null <"${QALUM_CONFIG_HOME:-$HOME/.qalum}/config" | grep -q '"interactive":false'; then
		return 1
	fi
	[ -t 0 ]
}

# One answer line from stdin (a terminal, or with --interactive whatever stdin is). The end of input is no answer.
ask() {
	printf '%s' "$1" >&2
	if ! IFS= read -r answer; then
		printf '\n' >&2
		usage_error 'no answer: the input ended'
	fi
	answer=$(printf '%s' "$answer" | tr -d '\r' | sed 's/^[[:space:]]*//; s/[[:space:]]*$//')
}

# pick HEADING MARKED CHOICES...: a numbered menu, the MARKED ones marked. Enter keeps the marked ones, 0 picks none,
# numbers pick exactly those. Sets $picked.
pick() {
	heading=$1
	marked=$2
	shift 2
	while :; do
		say "$heading"
		i=0
		for p in "$@"; do
			i=$((i + 1))
			if contains "$marked" "$p"; then m=x; else m=' '; fi
			if installed "$p"; then s=' (installed)'; else s=; fi
			say "$(printf '  [%s] %s. %-8s %s: %s%s' "$m" "$i" "$p" "$(plugin "$p" title)" "$(plugin "$p" summary)" "$s")"
		done
		ask 'Numbers separated by spaces or commas, 0 for none, Enter for the marked ones: '
		if [ -z "$answer" ]; then picked=$marked; return; fi
		if [ "$answer" = 0 ]; then picked=; return; fi
		picked=
		ok=1
		for t in $(printf '%s' "$answer" | tr ',' ' '); do
			case $t in *[!0-9]*) ok=; break ;; esac
			if [ "$t" -lt 1 ] || [ "$t" -gt $# ]; then ok=; break; fi
			eval "p=\${$t}"
			contains "$picked" "$p" || picked="$picked $p"
		done
		picked=${picked# }
		[ -z "$ok" ] || return 0
		say "'$answer' is not a choice: give numbers from 1 to $#, 0 or nothing."
	done
}

# Refuses, before anything changes, while one of these plugins runs from where it is installed.
assert_not_running() {
	for p in $1; do
		running=$(plugin "$p" running | tr '\n' ' ')
		[ -z "$running" ] || die "$(plugin "$p" title) is running from $(plugin "$p" where) (PID ${running% }). Exit it and run this again to $2 it; exiting it leaves the qalum daemon and its tunnels running."
	done
}

# macOS: /Applications may need sudo. Linux: the launcher is the user's, so not as root. cli-plugins sits next to the
# CLI, which may need sudo like the CLI itself.
DSUDO=
PSUDO=
desktop_writable() {
	desktop_paths
	if [ "$os" = linux ]; then
		[ "$(id -u)" -ne 0 ] || die "Qalum Desktop is set up for the user who runs this (its launcher is per user): run this as that user, not as root; sudo is used where the CLI's directory needs it"
	else
		# The bundle is replaced or removed as a whole, so only Qalum Desktop's.
		if [ -e "$desktop_bundle" ] && ! grep -q 'net.qalum.desktop' "$desktop_bundle/Contents/Info.plist" 2>/dev/null; then
			die "$desktop_bundle is not Qalum Desktop; it is left alone"
		fi
		if [ "$(id -u)" -ne 0 ] && [ ! -w "$(dirname "$desktop_bundle")" ]; then
			command -v sudo >/dev/null 2>&1 || die "$(dirname "$desktop_bundle") is not writable and sudo is not available: run this as an administrator"
			DSUDO=sudo
		fi
	fi
	plugins_writable
}

# Sets PSUDO when cli-plugins (plugins_dir) needs sudo, like the CLI's directory.
plugins_writable() {
	if [ "$(id -u)" -ne 0 ]; then
		probe=$plugins_dir
		while [ ! -d "$probe" ]; do probe=$(dirname "$probe"); done
		if [ ! -w "$probe" ]; then
			command -v sudo >/dev/null 2>&1 || die "$plugins_dir is not writable and sudo is not available: run this as a user who can write next to the qalum CLI"
			PSUDO=sudo
		fi
	fi
}

# ---------------------------------------------------------------- an existing install
resolve() {
	r=$1
	n=0
	while [ -L "$r" ] && [ "$n" -lt 40 ]; do
		l=$(readlink "$r")
		case $l in
			/*) r=$l ;;
			*) r=$(dirname "$r")/$l ;;
		esac
		n=$((n + 1))
	done
	printf '%s/%s\n' "$(cd "$(dirname "$r")" && pwd -P)" "$(basename "$r")"
}

# The qalum on PATH, else in /usr/local/bin or ~/.local/bin; empty when there is none.
find_cli() {
	f=$(command -v qalum 2>/dev/null || true)
	case $f in /*) printf '%s\n' "$f"; return ;; esac
	for d in /usr/local/bin "$HOME/.local/bin"; do
		if [ -x "$d/qalum" ]; then printf '%s\n' "$d/qalum"; return; fi
	done
}

# sudo for writing in $1 when this user cannot; empty when not needed.
sudo_for() {
	SUDO=
	if [ "$(id -u)" -ne 0 ]; then
		probe=$1
		while [ ! -d "$probe" ]; do probe=$(dirname "$probe"); done
		if [ ! -w "$probe" ]; then
			command -v sudo >/dev/null 2>&1 || return 1
			SUDO=sudo
		fi
	fi
}

# ---------------------------------------------------------------- uninstall
if [ -n "$uninstall" ]; then
	present=$(installed_plugins)
	config_home=${QALUM_CONFIG_HOME:-$HOME/.qalum}
	if [ -n "$all" ]; then
		found=$(find_cli)
		cli=
		if [ -n "$found" ]; then
			cli=$(resolve "$found")
			case $("$cli" version 2>/dev/null || true) in
				"qalum "*) ;;
				*) die "$cli is not the qalum CLI; it is left alone" ;;
			esac
		fi
		if [ -z "$force" ] && ! can_ask; then
			usage_error "refusing uninstall --all without --force (non-interactive)" "$SELF --uninstall --all --force"
		fi
		assert_not_running "$present" uninstall
		what=
		[ -z "$cli" ] || what="the qalum CLI ($cli)"
		[ -z "$present" ] || what="${what:+$what; }plugins: ${present% }"
		if [ -z "$what" ]; then say "Neither the qalum CLI nor a plugin is installed; nothing to remove."; exit 0; fi
		for p in $present; do plugin "$p" check; done
		if [ -z "$force" ]; then
			say "This removes $what."
			say "A running qalum daemon is stopped and its tunnels close. The configuration ($config_home) is kept."
			ask 'Continue? [y/N] '
			case $answer in y|Y|yes|YES) ;; *) say 'cancelled; nothing was removed'; exit 1 ;; esac
		fi
		for p in $present; do plugin "$p" remove; done
		if [ -z "$cli" ]; then say 'No qalum CLI was found; the plugins are removed.'; exit 0; fi

		# Starting the daemon at boot: when turning it off fails, the CLI stays so it can be run again.
		if [ -n "$autostart_dry_run" ]; then
			"$cli" daemon autostart disable --dry-run >&2 || true
		elif "$cli" daemon autostart status --json 2>/dev/null | tr -d ' \n' | grep -q '"enabled":true'; then
			if "$cli" daemon autostart disable >&2; then
				[ "$os" != darwin ] || say 'qalum cannot do the root steps itself: run the commands it printed above.'
			else
				say "qalum daemon autostart disable failed; the CLI is kept so it can be run."
				say "Fix what it reported above, run '$cli daemon autostart disable', then run $SELF --uninstall --all again."
				exit 1
			fi
		fi
		status=$("$cli" daemon status --json 2>/dev/null || true)
		if printf '%s' "$status" | tr -d ' \n' | grep -q '"running":true'; then
			pid=$(printf '%s' "$status" | tr -d ' \n' | sed -n 's/.*"pid":\([0-9]*\).*/\1/p')
			"$cli" daemon stop >&2 || { say 'qalum daemon stop failed; the CLI is kept.'; exit 1; }
			n=0
			while [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null && [ "$n" -lt 30 ]; do sleep 1; n=$((n + 1)); done
		fi
		if [ "$(id -u)" -ne 0 ]; then
			"$cli" completion install --uninstall >&2 ||
				say "Tab completion was not removed; the block it left in your shell's startup file loads nothing once qalum is gone."
		fi
		sudo_for "$(dirname "$cli")" || die "$(dirname "$cli") is not writable and sudo is not available: run this as a user who can write there"
		$SUDO rm -f "$cli"
		# A link on PATH that pointed at it goes too.
		if [ "$found" != "$cli" ] && [ -L "$found" ]; then
			sudo_for "$(dirname "$found")" && $SUDO rm -f "$found" || say "$found still links to the removed CLI; remove it."
		fi
		say "qalum is uninstalled. The configuration ($config_home) is kept."
		exit 0
	fi

	if [ -z "$chosen" ]; then
		can_ask || usage_error "missing required options: the plugins to uninstall (--uninstall <plugin>[,<plugin>]), or --all" \
			"$SELF --uninstall desktop" "$SELF --uninstall --all --force"
		if [ -z "$present" ]; then say 'No plugin is installed. --uninstall --all also removes the qalum CLI.'; exit 0; fi
		# shellcheck disable=SC2086 # the installed plugins, one argument each
		pick 'Plugins to uninstall (the qalum CLI stays; --all removes it too):' '' $present
		chosen=$picked
		if [ -z "$chosen" ]; then say 'Nothing chosen; nothing was removed.'; exit 0; fi
	fi
	removing=
	for p in $chosen; do
		if installed "$p"; then removing="$removing $p"; else say "$(plugin "$p" title) is not installed; nothing to remove."; fi
	done
	assert_not_running "$removing" uninstall
	for p in $removing; do plugin "$p" check; done
	for p in $removing; do plugin "$p" remove; done
	exit 0
fi

# ---------------------------------------------------------------- the version asked for
# Prints "<version> <tag>": the release version in the asset names and the Go SemVer tag that carries it.
tags_for() {
	v=${1#v}
	if printf '%s\n' "$v" | grep -Eq '^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-(alpha|beta|rc)\.[1-9][0-9]*)?$'; then
		printf '%s v%s\n' "$v" "$v"
	else
		return 1
	fi
}
if [ -n "$want" ]; then
	tags_for "$want" >/dev/null || die "'$want' is not a release version: vX.Y.Z or vX.Y.Z-(alpha|beta|rc).N (leading v optional)"
fi

# ---------------------------------------------------------------- which plugins (CD-030, CD-031)
if [ -z "$plugins_given" ] && [ -z "$no_plugins" ]; then
	can_ask || usage_error "missing required options: --plugins <plugin>[,<plugin>] or --no-plugins" \
		"$SELF --plugins desktop" "$SELF --no-plugins"
	# shellcheck disable=SC2086 # the catalogue, one argument each
	pick 'The qalum CLI is installed or upgraded. Plugins to install or upgrade with it:' "$(installed_plugins)" $PLUGINS
	chosen=$picked
fi
for p in $chosen; do plugin "$p" check; done
assert_not_running "$chosen" upgrade

command -v curl >/dev/null 2>&1 || die "curl is required"
if contains "$chosen" desktop; then
	command -v tar >/dev/null 2>&1 || die "tar is required to install Qalum Desktop"
fi
if command -v sha256sum >/dev/null 2>&1; then
	sha256() { sha256sum "$1" | cut -d' ' -f1; }
elif command -v shasum >/dev/null 2>&1; then
	sha256() { shasum -a 256 "$1" | cut -d' ' -f1; }
elif command -v openssl >/dev/null 2>&1; then
	sha256() { openssl dgst -sha256 "$1" | sed 's/.*= *//'; }
else
	die "sha256sum, shasum or openssl is required to check the download"
fi

# ---------------------------------------------------------------- an existing install
existing=$(find_cli)
current=
if [ -n "$existing" ]; then
	existing=$(resolve "$existing")
	current=$("$existing" version 2>/dev/null || true)
	case $current in
		"qalum "*) ;;
		*) die "$existing is not the qalum CLI (it says '${current:-nothing}' to 'version'); move it aside and run this again" ;;
	esac
	target=$existing
else
	target=/usr/local/bin/qalum
fi
dir=$(dirname "$target")

if ! sudo_for "$dir"; then
	if [ -z "$existing" ]; then
		target=$HOME/.local/bin/qalum
		dir=$(dirname "$target")
	else
		die "$dir is not writable and sudo is not available: run this again as a user who can write there"
	fi
fi

# ---------------------------------------------------------------- scratch space
tmp=$(mktemp -d 2>/dev/null || mktemp -d -t qalum-install)
chmod 700 "$tmp"
cleanup() { rm -rf "$tmp"; }
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# GitHub API request (sends GITHUB_TOKEN only here, never to CDN download redirects).
api_get() {
	if [ -n "${GITHUB_TOKEN:-}" ]; then
		printf 'header = "Authorization: Bearer %s"\n' "$GITHUB_TOKEN" >"$tmp/api.cfg"
		curl -sS -L -K "$tmp/api.cfg" \
			-H 'Accept: application/vnd.github+json' \
			-H 'X-GitHub-Api-Version: 2022-11-28' \
			-H 'User-Agent: qalum-installer' \
			-o "$2" -w '%{http_code}' "$1"
		rc=$?
		rm -f "$tmp/api.cfg"
		return $rc
	fi
	curl -sS -L \
		-H 'Accept: application/vnd.github+json' \
		-H 'X-GitHub-Api-Version: 2022-11-28' \
		-H 'User-Agent: qalum-installer' \
		-o "$2" -w '%{http_code}' "$1"
}

# Public release asset download.
dl_get() {
	curl -sS -L -H 'User-Agent: qalum-installer' -o "$2" -w '%{http_code}' "$1"
}

# ---------------------------------------------------------------- the release
api=$GITHUB_API/repos/$REPO
version=
tag=
if [ -n "$want" ]; then
	# shellcheck disable=SC2046 # the version and its tags, split on purpose
	set -- $(tags_for "$want")
	version=$1
	shift
	if [ -z "${QALUM_INSTALL_GITHUB_API:-}" ] && [ $# -eq 1 ]; then
		# Avoid anonymous GitHub REST API rate limits (60/hr): verify directly via SHA256SUMS below.
		tag=$1
	else
		for t in "$@"; do
			status=$(api_get "$api/releases/tags/$t" "$tmp/release.json") || die "could not reach $GITHUB_API"
			case $status in
				200) tag=$t; break ;;
				404) ;;
				403) die "GitHub API answered HTTP 403 for release $t (rate limit? Set GITHUB_TOKEN and try again)" ;;
				*) die "GitHub API answered HTTP $status for release $t: $(cat "$tmp/release.json")" ;;
			esac
		done
		[ -n "$tag" ] || die "there is no release $version in $REPO (looked for tag $*)"
	fi
else
	if [ -z "${QALUM_INSTALL_GITHUB_API:-}" ]; then
		# Resolve latest release tag via GitHub web redirect (no REST API rate limit).
		loc=$(curl -sS -I -H 'User-Agent: qalum-installer' "$GITHUB_BASE/$REPO/releases/latest" 2>/dev/null \
			| tr -d '\r' | sed -n 's/^[Ll][Oo][Cc][Aa][Tt][Ii][Oo][Nn]:[[:space:]]*//p' | head -n 1 || true)
		case $loc in
			*/releases/tag/*)
				tag=${loc##*/releases/tag/}
				tag=${tag%%\?*}
				tag=${tag%%\#*}
				;;
			*/releases|*/releases/)
				die "$REPO has no published release yet"
				;;
		esac
	fi
	if [ -z "$tag" ]; then
		status=$(api_get "$api/releases/latest" "$tmp/latest.json") || die "could not reach $GITHUB_API"
		case $status in
			200) ;;
			404) die "$REPO has no published release yet" ;;
			403) die "GitHub API answered HTTP 403 for latest release (rate limit? Set GITHUB_TOKEN and try again)" ;;
			*) die "GitHub API answered HTTP $status for latest release: $(cat "$tmp/latest.json")" ;;
		esac
		tag=$(grep -o '"tag_name"[[:space:]]*:[[:space:]]*"[^"]*"' "$tmp/latest.json" | head -n 1 | sed 's/.*"\([^"]*\)"$/\1/')
		[ -n "$tag" ] || die "GitHub API response for latest release has no tag_name"
	fi
	v=${tag#v}
	case $v in
		*.*.*) version=$v ;;
		*.*) version=$v.0 ;;
		*) die "latest release tag '$tag' is not a recognized version" ;;
	esac
fi

asset=qalum-$version-$platform
case $current in
	"qalum v$version") action="Reinstalling qalum v$version" ;;
	"qalum "*) action="Updating qalum ${current#qalum } to v$version" ;;
	*) action="Installing qalum v$version" ;;
esac
say "$action ($platform) in $target"
for p in $chosen; do say "With $(plugin "$p" title) v$version"; done

# ---------------------------------------------------------------- download and check
# Every file is downloaded and checked before anything is replaced.
download=$GITHUB_BASE/$REPO/releases/download/$tag
status=$(dl_get "$download/SHA256SUMS" "$tmp/SHA256SUMS") || die "could not reach $GITHUB_BASE"
if [ -n "$want" ] && [ "$status" = 404 ]; then
	die "there is no release $version in $REPO (looked for tag $tag)"
fi
[ "$status" = 200 ] || die "release $tag has no SHA256SUMS (HTTP $status)"

# fetch NAME WHAT: downloads one asset to $tmp/NAME and checks it; nothing is installed when it is missing or differs.
fetch() {
	expected=$(awk -v f="$1" '$2 == f || $2 == "*" f { print $1; exit }' "$tmp/SHA256SUMS")
	[ -n "$expected" ] || die "SHA256SUMS of release $tag has no line for $1: $2 is not released for $platform in $version"
	status=$(dl_get "$download/$1" "$tmp/$1") || die "could not reach $GITHUB_BASE"
	[ "$status" = 200 ] || die "release $tag has no $1 (HTTP $status): $2 may not be built for $platform in $version"
	actual=$(sha256 "$tmp/$1")
	[ "$actual" = "$expected" ] || die "$1 does not match SHA256SUMS (got $actual, want $expected); nothing was installed"
}
for p in $chosen; do fetch "$(plugin "$p" asset "$version")" "$(plugin "$p" title)"; done
fetch "$asset" 'the qalum CLI'
chmod 755 "$tmp/$asset"

# ---------------------------------------------------------------- install the CLI
# The new file goes next to the old one and is renamed over it, so a running daemon keeps its file and a failed
# step leaves the old binary in place.
$SUDO mkdir -p "$dir"
staged=$dir/.qalum.install.$$
$SUDO cp "$tmp/$asset" "$staged"
$SUDO chmod 755 "$staged"
said=$("$staged" version 2>&1 || true)
if [ "$said" != "qalum v$version" ]; then
	$SUDO rm -f "$staged"
	die "the downloaded binary says '$said', not 'qalum v$version'; nothing was replaced"
fi
$SUDO mv -f "$staged" "$target"

say "qalum v$version is installed: $target"
# Reached by name already (its directory, or a symlink on PATH): nothing to add.
if [ -z "$(command -v qalum 2>/dev/null || true)" ]; then
	say "$dir is not on your PATH; add it, e.g. in ~/.profile: export PATH=\"$dir:\$PATH\""
fi

# ---------------------------------------------------------------- tab completion
# `completion install` writes under the user's home: run as this user, never with sudo. It replaces what an
# earlier run wrote, so an upgrade refreshes the completion script. The binary is installed either way; a
# completion that could not be set up is said, not a failure.
if [ -n "$no_completion" ]; then
	:
elif [ "$(id -u)" -eq 0 ]; then
	say "Running as root, so tab completion is not set up (it would go into root's home). As yourself, run: $target completion install"
elif ! "$target" completion install >&2; then
	say "Tab completion was not set up; run '$target completion install', naming your shell if it was not found (bash, zsh, fish)."
fi

# ---------------------------------------------------------------- start the daemon at boot
# Run on every install and upgrade, as this user: the boot entry carries this binary's arguments. What qalum
# cannot do itself it prints; when it fails, everything else is still installed.
if [ -n "$autostart_dry_run" ]; then set -- daemon autostart enable --dry-run; else set -- daemon autostart enable; fi
if "$target" "$@" >&2; then
	[ -n "$autostart_dry_run" ] || [ "$os" != darwin ] || say 'qalum cannot do the root steps itself: run the commands it printed above.'
else
	code=$?
	say "qalum daemon autostart enable failed (exit code $code); the daemon will not start at boot yet."
	say "Fix what it reported above, then run: $target daemon autostart enable"
fi

# ---------------------------------------------------------------- plugins
for p in $chosen; do plugin "$p" install "$tmp/$(plugin "$p" asset "$version")" "$version"; done

case $current in
	"qalum "*) say "If the qalum daemon is running, run 'qalum daemon restart': it keeps running the old version, and an older daemon may refuse the new CLI's commands until it is restarted." ;;
esac
