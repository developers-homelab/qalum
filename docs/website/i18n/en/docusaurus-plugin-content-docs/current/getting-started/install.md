---
sidebar_position: 2
title: Install Qalum
description: Install, upgrade, or uninstall the Qalum CLI, Desktop app, and compose plugin on Windows, macOS, and Linux with a single official installer script.
---

# Install Qalum

**What you'll accomplish on this page**: Install the core Qalum command (`qalum`) on your computer, along with optional plugins for Qalum Desktop (`desktop`) and stacks (`compose`).

Using the official installer script is the easiest way to get started: it automatically detects your operating system and CPU architecture (Intel or Apple Silicon / ARM64), downloads the matching files from GitHub, verifies file integrity for you, and sets up shell tab completion and the background startup service.

:::info Before you begin
- If you want both Qalum Desktop and the compose plugin alongside the CLI, keep `desktop,compose` as written in the commands below.
- If you only need the command-line tool, replace `--plugins desktop,compose` with `--no-plugins` (or `-NoPlugins` on Windows).
:::

## Installing on Windows

1. Download `qalum-installer.ps1` from the [Qalum GitHub repository](https://github.com/developers-homelab/qalum/blob/main/scripts/qalum-installer.ps1).
2. Open **PowerShell** (either Windows PowerShell 5.1 or PowerShell 7 works), change into your Downloads folder, and run:

```powershell
Set-ExecutionPolicy -Scope Process -ExecutionPolicy Bypass -Force
.\qalum-installer.ps1 -Plugins desktop,compose
```

:::note Why is the first `Set-ExecutionPolicy` line needed?
By default, Windows blocks downloaded scripts that don't have a commercial digital signature and displays a red error saying the script is not digitally signed. Adding `-Scope Process` **temporarily allows scripts only inside this single PowerShell window**—closing the window restores your system defaults without changing any machine-wide security policy, and `qalum` works immediately in the same window once installation finishes.
:::

The installer does not need administrator privileges to place files in your user folder and add them to `PATH`. Only the final step—registering the background service to start automatically at boot—requires administrator privileges. If it tells you permissions are needed, open a separate PowerShell window as Administrator and paste the single command printed on screen (everyday use still works either way).

## Installing on macOS and Linux

Open your terminal and run this single command:

```bash
curl -fsSL https://raw.githubusercontent.com/developers-homelab/qalum/main/scripts/qalum-installer.sh \
  | sh -s -- --plugins desktop,compose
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

As long as you see a version number (for example, `qalum v0.8.0`) and `compose*` and `desktop*` appear in the command list (the asterisk marks a loaded plugin), your installation is ready to go!

## Upgrading or Uninstalling Later

Upgrades and uninstalls both use **the same installer script**, and you never have to worry about losing your setup—**uninstalling never deletes your account config or keys folder (`~/.qalum`)**.

### Upgrading to the latest version

Re-run the same installation command to update in place. To pin a specific version, add `--version 0.8.0` (`-Version 0.8.0` on Windows).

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
sh qalum-installer.sh --uninstall desktop

# Remove everything (all plugins, boot entries, background daemon, and CLI)
sh qalum-installer.sh --uninstall --all --force
```

```powershell title="Windows PowerShell"
.\qalum-installer.ps1 -Uninstall desktop
.\qalum-installer.ps1 -Uninstall -All -Force
```

> Want to verify `SHA256SUMS` manually or compile from source? See [Advanced Reference: Building from Source](../developers/source-and-design).

:::tip Next step
With Qalum installed, take five minutes to open your very first live tunnel → **[Open Your First Tunnel in 5 Minutes](./first-tunnel)**.
:::
