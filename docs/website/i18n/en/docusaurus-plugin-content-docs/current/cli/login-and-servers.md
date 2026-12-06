---
sidebar_position: 1
title: Connecting to Servers and Logging In
description: Manage multiple Qalum servers, complete device login safely across environments (local, SSH, remote desktop), check your identity, and log out cleanly.
---

# Connecting to Servers and Logging In

**What you'll learn on this page**: How to point Qalum at the server you want to use, authorize a device key for this machine, check your login status, and switch accounts or log out safely.

## Why Does Login Open a Browser Instead of Asking for a Password?

In Qalum, your username and password are only used to sign in to the web console—**they are never stored on your development machine**. When you run `qalum login`:

1. Your computer generates its own dedicated **device key** locally (the private key never leaves your disk).
2. It sends the public key to the server and asks you to sign in to the web console in your browser to **approve this machine yourself**.
3. Later, if a laptop is lost or handed off, you can revoke just that machine's key in the web console without affecting any of your other computers.

## Choose a Login Flow for Your Environment

### Scenario 1: Right at Your Own Computer (Most Common)

```bash
qalum login https://control.example.com --name work
```

Your browser opens the approval screen automatically. Confirm that the `SHA256:...` fingerprint matches what's shown in your terminal, then click **Approve**. Once approved, `work` is automatically saved and set as your default server (if approval fails or you cancel midway, no leftover config is saved).

### Scenario 2: Connected to a Remote Dev Machine Over SSH

When a remote machine can't open a browser, add `--no-browser` (even without it, Qalum still prints the URL):

```bash
qalum login https://control.example.com --name work --no-browser
```

Copy the approval URL printed in the terminal and open it in **the browser on your own laptop** to approve. That link identifies the remote machine's key, so opening it from anywhere works just fine.

### Scenario 3: Over Remote Desktop Where Copying URLs Is Tricky

When working through AnyDesk, NoMachine, or a server-room monitor, pass `--qrcode`:

```bash
qalum login work --qrcode
```

The terminal prints a QR code directly on screen—scan it with your phone and click Approve in your mobile browser.

### If Your Account Requires a Confirmation Code

If you've turned on the confirmation code under **My credentials** in the web console for extra protection, the approval page shows a short code like `K7Q2-M9XD` after you approve. Type it into the terminal prompt (up to 5 attempts) to finish logging in.

## Managing Multiple Servers Across Environments

If you work with both a staging environment (`staging`) and a production environment (`prod`), save each under a memorable name and switch your default whenever you like:

```bash
# Add servers (a bare hostname defaults to https://; use explicit http:// for local testing)
qalum config server add staging --host control.staging.example.com
qalum config server add prod --host control.example.com

# List all saved servers
qalum config server list

# Switch the default server (used by commands that omit --server)
qalum config server use staging

# Update a server URL or remove a server
qalum config server modify staging --host https://control2.staging.example.com
qalum config server remove staging
```

:::note Good to know: no duplicate server entries
`https://Control.Example.com:443/` and `control.example.com` are automatically recognized as the same server, so you won't accidentally save duplicates. Anywhere Qalum accepts a server name (such as `--server`, `login`, or `logout`), you can pass the URL directly too.
:::

## Checking Your Identity, Switching Accounts, and Logging Out

### Check Login Status for Every Server

```bash
qalum whoami
```

This lists every server you've saved, whether this machine is authenticated with a device key or an environment-variable API key, and which account it opens tunnels under.

### Already Logged In, but Want to Switch Accounts or Rotate Keys?

Running `qalum login work` again for the same server won't issue a new key by default—it tells you your existing key is still active and keeps using it. If you want to switch accounts or rotate keys, add `--new-key`:

```bash
qalum login work --new-key --label "Work laptop"
```

Once the new key is approved, Qalum **automatically revokes the replaced key on the server** so no old key is left behind, and any open tunnels seamlessly reconnect with the new key.

### Log Out and Revoke Your Key

```bash
qalum logout work    # Log out of work only
qalum logout         # Log out of all servers
```

`logout` first asks the server to revoke this machine's key (closing its open tunnels immediately), then deletes the key file on disk. If you're offline and can't reach the server, Qalum still deletes the local file and reminds you to revoke the key manually in the web console when you're back online.

:::tip Next step
Now that you're logged in, learn the everyday workflow for opening, checking, and closing tunnels → **[Opening, Checking, and Closing Tunnels](./tunnels)**.
:::
