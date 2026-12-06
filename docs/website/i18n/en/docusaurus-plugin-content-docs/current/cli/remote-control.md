---
sidebar_position: 5
title: "Away from Your Desk: Using Qalum Remote"
description: Pair this machine with Qalum Remote so you can safely open and close tunnels on your office or home computer from the web console while you're away.
---

# Away from Your Desk: Using Qalum Remote

**What you'll learn on this page**: How to set up **Qalum Remote** so that when you're on the road, in a meeting room, or working from home, you can simply open the web console in your browser to turn tunnels on or off on this machine.

## First, Peace of Mind: How Remote Stays Safe

Allowing remote control might sound concerning at first, so Qalum Remote builds in four layers of protection:

1. **You must pair the machine yourself**: Turning it on the first time requires re-authenticating in your browser and entering an 8-character pairing code. Server admins can also control per account who is allowed to use Remote.
2. **Only fixed-target connections can be opened remotely**: Your personal (user config) connections become available automatically once Remote is enabled, and you can exclude any you want to keep private. **Local config connections** (from `.qalum/config`) are **disallowed by default** since they may come from external repositories—you must inspect the actual forwarding target on this machine and allow them explicitly.
3. **Dangerous targets are always blocked**: Auto port (`auto`) and cloud metadata addresses (such as `169.254.169.254`) can never be opened over Remote.
4. **60-second disconnect auto-close**: Every remotely opened tunnel carries a 60-second renewable lease. If this machine loses contact with the server for more than 60 seconds—or if pairing is revoked—all remotely opened tunnels shut down automatically so nothing stays exposed unattended.

## Step 1: Turn On Remote and Pair This Machine

On the computer you want to control remotely, run:

```bash
qalum remote on
# Add --server work to target a specific server
```

The first time you enable Remote for a server, the terminal prints a confirmation URL and an 8-character pairing code:

```text
Pairing this machine with work. Confirm it in the web console, signed in as the account this machine logged in as:

  https://control.example.com/console/remote/pair/rd_8c1f

Enter this code there: ABCD-EFGH
Waiting for confirmation (Ctrl-C cancels)...
```

Open the URL, enter the code (valid for 10 minutes), and confirm—pairing is complete! From this point on:
- The background daemon maintains a standby connection to the server and **won't shut down from inactivity** even when no tunnels are open.
- Even after a reboot (as long as autostart is configured), the daemon automatically reconnects to the same server on standby.

## Step 2: Fine-Tune Which Connections Can Be Controlled Remotely

### Exclude Sensitive Personal Connections

Once `remote on` is active, every connection in your personal `~/.qalum/config` (user config) can be toggled from the web console by default. If there's a sensitive service (like an internal NAS) you don't want appearing in the web UI, exclude it for that server:

```bash
qalum remote disallow nas --global --server work

# Allow it again later if you change your mind:
qalum remote allow nas --global --server work
```

### Allow a Local Config Connection

If you also want to control a connection defined in a local config (`.qalum/config`), move into that folder and allow it explicitly:

```bash
cd ~/src/shop
qalum remote allow web --local
```

The terminal shows the exact forwarding host, resolved IP, and port, and only enables it after you review and press `y`. (If that connection's host or port is ever modified later, authorization is automatically invalidated and you'll be asked to confirm again so nobody can quietly swap the destination.) To revoke access later, run `qalum remote disallow web --local`.

> Note: Stacks (`qalum-compose.yaml`) do not support Qalum Remote.

## Optional: Let the Web Console Add or Edit Connections

By default, the web console can **only start and stop** connections you've already saved. If you'd like to create or modify personal connections for this machine from the web console while away, turn on remote connection management (requires the `remote:configure` permission on your server account, included in the built-in `admin` role):

```bash
qalum remote manage on --server work
qalum remote manage off --server work
```

Even with this enabled, connections created or edited from the web console can **only forward to localhost (`localhost`, `127.0.0.1`, or `::1`)**—they can never be used to scan or reach other machines on your internal network.

## Checking Status and Turning Remote Off Anytime

```bash
# View Remote status per server and see which connections are allowed, excluded, or changed
qalum remote status

# Temporarily turn Remote off (immediately closes remotely opened tunnels, but keeps pairing so the next remote on doesn't require re-pairing)
qalum remote off --server work
```

Tunnels you started manually right at this computer stay open when you run `remote off`.
