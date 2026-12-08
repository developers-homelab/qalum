---
sidebar_position: 2
title: Install Qalum
description: Install, upgrade, or uninstall the Qalum CLI, Desktop app, and compose plugin on Windows, macOS, and Linux with a single one-line command.
---

# Install Qalum

**What you'll accomplish on this page**: Install the core Qalum command (`qalum`) on your computer, along with optional plugins for Qalum Desktop (`desktop`) and stacks (`compose`).

Using the official one-line installer is the easiest way to get started: no GitHub sign-in required, automatic OS and CPU architecture detection (Intel or Apple Silicon / ARM64), automatic `SHA256SUMS` integrity verification from GitHub Releases, plus shell tab completion and background startup service setup.

:::info Before you begin
- Want to pick plugins interactively during installation? Just run the interactive one-line command below.
- If you only need the CLI tool, use `--no-plugins` on macOS/Linux or `$env:QALUM_NO_PLUGINS='1'` on Windows.
:::

## Installing on Windows

Open **PowerShell** (Windows PowerShell 5.1 or PowerShell 7 both work) and run this single line—no manual file download and no `Set-ExecutionPolicy` change needed:

```powershell
irm https://developers-homelab.github.io/qalum/install.ps1 | iex
```

The installer opens an interactive menu so you can choose which plugins (`desktop`, `compose`) to install alongside the CLI. For **non-interactive one-line automation**, set environment variables before piping to `iex`:

```powershell
# Install CLI + Qalum Desktop + compose plugin
$env:QALUM_PLUGINS='desktop,compose'; irm https://developers-homelab.github.io/qalum/install.ps1 | iex

# Install CLI only (no plugins)
$env:QALUM_NO_PLUGINS='1'; irm https://developers-homelab.github.io/qalum/install.ps1 | iex
```

The installer needs no administrator privileges to place files in your user folder (`%LOCALAPPDATA%\Programs\qalum`), update `PATH`, and register Qalum Desktop in Windows **Settings → Apps**. Only the final step—registering the background service to start automatically at boot—requires administrator privileges. If prompted, open a separate PowerShell window as Administrator and paste the single command printed on screen (everyday use still works either way).

## Installing on macOS and Linux

Open your terminal and run this single command:

```bash
curl -fsSL https://developers-homelab.github.io/qalum/install.sh | sh -s -- --plugins desktop,compose
```

If you only need the CLI with no plugins:

```bash
curl -fsSL https://developers-homelab.github.io/qalum/install.sh | sh -s -- --no-plugins
```

By default, the script installs to `/usr/local/bin/qalum` (prompting for your `sudo` password if that directory requires elevation; without `sudo`, it installs to `~/.local/bin/qalum` and tells you how to add it to `PATH`).
- **macOS**: Qalum Desktop is installed to `/Applications/Qalum Desktop.app`, so you can open it from Launchpad or Spotlight like any other app.
- **Linux**: Qalum Desktop creates an entry in your application menu automatically (run the installation as your regular login account, not as `root`).

:::caution macOS: "cannot be opened because the developer cannot be verified" after a manual download
The binaries are not yet notarized by Apple. If you downloaded them manually through a browser, clear the quarantine attribute in your terminal to open them:
```bash
xattr -d com.apple.quarantine qalum
xattr -dr com.apple.quarantine "Qalum Desktop.app"
```
:::

## Verify Your Installation

Run these two commands in your terminal:

```bash
qalum version
qalum --help
```

As long as you see a version number (for example, `qalum v0.9.0`) and `compose*` and `desktop*` appear in the command list (the asterisk marks a loaded plugin), your installation is ready to go!

## Upgrading or Uninstalling Later

Upgrades and uninstalls both use **the same official installer**, and you never have to worry about losing your setup—**uninstalling never deletes your account config or keys folder (`~/.qalum`)**.

### Upgrading to the latest or a specific version

Re-run the same installation command to update in place. To pin a specific version (such as `v0.9.0` or a prerelease like `v0.9.0-rc.1`):

```powershell title="Windows PowerShell"
$env:QALUM_VERSION='v0.9.0'; $env:QALUM_PLUGINS='desktop,compose'; irm https://developers-homelab.github.io/qalum/install.ps1 | iex
```

```bash title="macOS / Linux"
curl -fsSL https://developers-homelab.github.io/qalum/install.sh | sh -s -- --plugins desktop,compose --version v0.9.0
```

:::tip Remember to restart the background daemon after upgrading
Upgrading updates the files on disk, while the daemon already running in the background remains on the previous version. Whenever it is convenient, run:
```bash
qalum daemon restart
```
(Restarting closes any currently open tunnels; simply reopen them afterward.)
:::

### Uninstalling

```bash title="macOS / Linux"
# Remove only Qalum Desktop (keeps the CLI and your config)
curl -fsSL https://developers-homelab.github.io/qalum/install.sh | sh -s -- --uninstall desktop

# Remove everything (all plugins, boot entries, background daemon, and CLI)
curl -fsSL https://developers-homelab.github.io/qalum/install.sh | sh -s -- --uninstall --all --force
```

```powershell title="Windows PowerShell"
# Qalum Desktop can be uninstalled from Windows Settings -> Apps, or via the saved local script:
& "$env:LOCALAPPDATA\Programs\qalum\qalum-installer.ps1" -Uninstall desktop

# Remove everything (all plugins, boot entries, background daemon, and CLI)
& "$env:LOCALAPPDATA\Programs\qalum\qalum-installer.ps1" -Uninstall -All -Force
```

> Want to verify `SHA256SUMS` manually or compile from source? See [Advanced Reference: Building from Source](../developers/source-and-design).

:::tip Next step
With Qalum installed, take five minutes to open your very first live tunnel → **[Open Your First Tunnel in 5 Minutes](./first-tunnel)**.
:::
