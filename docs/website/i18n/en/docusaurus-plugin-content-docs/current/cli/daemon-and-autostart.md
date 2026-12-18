---
sidebar_position: 6
title: Background Daemon, Autostart, and Health Checks
description: Understand how Qalum's background daemon and idle shutdown work, set up tunnels to reconnect automatically on boot, and diagnose issues fast with qalum doctor.
---

# Background Daemon, Autostart, and Health Checks

**What you'll learn on this page**: Why Qalum runs a background `daemon`, how to make key tunnels come back automatically when your computer boots, and how to diagnose connection trouble with a single health-check command.

## What Is the Daemon? Do I Need to Manage It?

Day to day, you **almost never need to manage it manually**.

When you run `qalum connect`, Qalum automatically starts a lightweight background helper (`daemon`) for your account. Every tunnel—whether started from the CLI, Desktop, or the compose plugin—is managed in one place by this daemon.

- **Automatic idle shutdown**: When started on demand, the daemon exits automatically **5 minutes after all tunnels have closed** so it doesn't sit around using memory. It stays running as long as any tunnel is active, Qalum Desktop is open, or Qalum Remote is enabled.
- **Want to change the idle timeout?**: Set `"daemonIdle": "15m"` in `~/.qalum/config` (your user config), or set the environment variable `QALUM_DAEMON_IDLE=15m`.

### Four Commands You Might Use Occasionally

```bash
qalum daemon status     # Check if the daemon is running, how many tunnels are open, and time until idle shutdown
qalum daemon start      # Start it manually ahead of time (for example, before using Compose or Desktop)
qalum daemon stop       # Close all tunnels and stop the daemon
qalum daemon restart    # Apply the new binary and reopen eligible tunnels
```

On `daemon restart`, the new daemon reopens detached tunnels using stored device keys. Foreground `connect` clients reconnect themselves. The command lists skipped tunnels and explains why it skipped detached `QALUM_TOKEN` tunnels, Remote tunnels and foreground `compose up` tunnels.

> Thoughtful touch: Read-only commands like `qalum ps`, `qalum logs`, and `qalum daemon status` simply tell you the daemon isn't running—they never spin up a background process just to answer a question.

## Auto-Start Specific Tunnels When Your Computer Boots

If you have an office workstation, Raspberry Pi, or test box where you want certain tunnels to **reconnect automatically after a reboot (even without signing in to a desktop session)**, all it takes is two steps:

### Step 1: Set a Restart Policy on the Connections You Want

The policy names work just like Docker's (and apply only to connections in your user config, using `--global`):

```bash
# Always open automatically whenever the daemon starts
qalum config connection modify web --restart always --global

# Open automatically unless you explicitly ran disconnect (or closed it from the console)
qalum config connection modify api --restart unless-stopped --global

# Reset to default (do not auto-start)
qalum config connection modify web --restart no --global
```

Each connection remembers **which server it was last opened on**, so even if you switch your default server later, your boot-time tunnels still connect to the right server.

### Step 2: Enable Daemon Autostart on Boot

```bash
# Preview what boot config Qalum would write (makes no system changes)
qalum daemon autostart enable --dry-run

# Register autostart for real
qalum daemon autostart enable

# Check status or disable autostart later
qalum daemon autostart status
qalum daemon autostart disable
```

How each operating system handles it:
- **Windows**: Creates a Task Scheduler entry (no saved password needed; starts before desktop sign-in). Run `enable` from a terminal opened **as Administrator**.
- **Linux**: Sets up a systemd user service and enables `linger`.
- **macOS**: Prints the `sudo` commands to install a LaunchDaemon—just copy and run them.

:::tip Boot-started daemons never idle out
A daemon launched at boot automatically runs with `--no-idle-shutdown`, so it stays on standby even when no tunnels are open—making it a great fit for Qalum Desktop and Qalum Remote.
:::

## Something Won't Connect? Run `qalum doctor` First!

Whenever a tunnel won't open, you're not sure which credential is active, or auto port isn't picking up your app, skip the guesswork and run a health check:

```bash
qalum doctor
```

It checks each piece in order and marks it `ok`, `warn`, or `fail`:
1. Config directory and config files (including any local config in the current directory) for syntax errors or name conflicts
2. Network reachability for every saved server
3. Which credential each server is using (device key or `QALUM_TOKEN`)
4. Background daemon status
5. Whether each saved connection's local port currently has a listener, and which process auto port matched (or whether multiple candidates were found)

If any check reports `fail`, `qalum doctor` exits with a non-zero status code—which also makes it a great preflight check in team startup scripts!
