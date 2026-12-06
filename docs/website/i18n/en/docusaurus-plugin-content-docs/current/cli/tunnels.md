---
sidebar_position: 2
title: Opening, Checking, and Closing Tunnels
description: Learn foreground vs. background tunnels, saved connections, one-off flag overrides, reading qalum ps output, and streaming live logs.
---

# Opening, Checking, and Closing Tunnels

**What you'll learn on this page**: How to master the four commands you'll use every day—`connect`, `ps`, `logs`, and `disconnect`—and when to save a connection versus opening a quick one-off tunnel.

## Quick One-Off Tunnels vs. Saved Connections

### Open a One-Off Tunnel (No Setup Needed)

Need a teammate to take a quick look at your local port `8080`? Just run:

```bash
qalum connect demo --app demo --service-port 8080
```

Once the tunnel opens, the terminal asks if you'd like to save `demo` for next time. Pass `--no-save` to skip the prompt, or `--save` to save it automatically.

### Use It Every Day? Save It as a Connection

For services you expose regularly, save a personal shortcut:

```bash
# Save a connection named myapp
qalum config connection add myapp --app myapp --service-port 3000

# Next time, just pass the name
qalum connect myapp

# Forgot what you named it? Run connect with no arguments to pick from an interactive menu!
qalum connect
```

When you need to update or clean up saved connections:

```bash
qalum config connection list                               # List all saved connections
qalum config connection modify myapp --service-port 8080   # Update settings permanently
qalum config connection rename myapp shop                  # Rename (close the tunnel first if running)
qalum config connection remove shop                        # Delete this saved shortcut
```

:::tip Just need a different port or URL for this one run?
No need to edit your config! Pass the override flags right after `connect`—they **only apply to this run**, and next time your saved values are used again:
```bash
qalum connect myapp --service-port 8080
qalum connect myapp --app myapp-test --server staging
```
:::

## Foreground vs. Background (`-d`)

| How to start | When it closes | Best for |
|---|---|---|
| **Foreground (default)**: `qalum connect myapp` | Closes automatically when you press `Ctrl-C` or close the terminal window | Quick tests and demos so you never forget to shut it down |
| **Background**: `qalum connect myapp -d` | The command returns right away while the tunnel stays running until you run `qalum disconnect` | All-day webhook endpoints without tying up a terminal tab |

If you want a connection to **always start in the background** without typing `-d` every time, save that option on the connection:

```bash
qalum config connection modify myapp --detach
```

:::note The same name can't run twice at once
Whether foreground or background, all tunnels are managed by the same background daemon. Trying to open `myapp` a second time from another terminal is blocked so you don't accidentally overwrite your own public URL.
:::

## What If Your Desired Name Is Already Taken?

By default, if you ask for `--app demo` and someone else on the server is already using `demo`, Qalum fails loudly rather than silently handing you a different URL you might not notice.

If you don't mind a random suffix (like `demo-7f3a`), add `--random`:

```bash
qalum connect myapp --random
```

> Note: Random fallback also has to be allowed on the server (`tunnels.randomFallback`). If your server has turned it off, the terminal tells you clearly to try another `--app` name.

## Seeing What's Running (`qalum ps`)

Want to check which URLs are currently open, whether closing your terminal will stop them, or whether requests are coming in? Run one command:

```bash
qalum ps
```

You'll see a clean status table:

```text
NAME  SERVER   REQUESTED  PUBLIC                             LOCAL      MODE      STATUS
----  ------   ---------  ------                             -----      ----      ------
demo  work     demo       https://demo-2.tunnel.example.com  3000       detached  connected · 14 reqs
web   work     web        https://web.tunnel.example.com     5174 auto  detached  connected · 3 reqs
api   work     api        https://api.tunnel.example.com     8080       detached  reconnecting · #3 · 8s
old   staging  old        —                                  3001       detached  ✗ auth rejected · qalum login staging
```

How to read it at a glance:
- **`MODE`**: `detached` means the tunnel keeps running after you close the terminal; `attached` means it closes alongside the terminal that opened it.
- **`connected · 14 reqs`**: Connected and healthy, with 14 requests forwarded so far.
- **`reconnecting · #3 · 8s`**: Temporary network drop—the background daemon is reconnecting automatically (no action needed).
- **`✗ ...` (no retry counter)**: A non-recoverable error (such as an expired key or a rejected name), with the exact command to fix it printed right alongside.

## Streaming Live Logs and Closing Tunnels

```bash
# Show recent logs for a tunnel; add -f to stream live
qalum logs myapp
qalum logs myapp -f

# Close a single tunnel (your saved connection stays intact)
qalum disconnect myapp

# Close every open tunnel at once
qalum disconnect --all
```

:::tip Common advanced setups
- **Local HTTPS services** (such as ASP.NET or Vite HTTPS with self-signed certificates): add `--service-protocol https` (local self-signed certificates aren't verified by default; add `--service-tls-verify` when forwarding to an internal HTTPS site with a trusted certificate).
- **Reserve a URL before starting your local app** (for local config or one-off tunnels): add `--no-check`. Visitors receive a friendly `503` while your app is still starting, and traffic flows immediately once it comes up.
:::
