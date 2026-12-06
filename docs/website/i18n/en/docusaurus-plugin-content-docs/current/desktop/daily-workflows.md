---
sidebar_position: 2
title: "Daily Workflows: Tunnels, Saved Connections, and Servers"
description: Add and log in to servers, create personal connection shortcuts, open tunnels in one click, inspect logs, and debug requests in Qalum Desktop.
---

# Daily Workflows: Managing Tunnels, Saved Connections, and Servers

**What you'll accomplish on this page**: Log in to a server the first time you open Qalum Desktop, turn your everyday services into one-click connection shortcuts, and monitor or debug running tunnels.

## Step 1: Add a Server and Log In

If you haven't logged in through the CLI yet, open **Servers & keys** in the left sidebar:

1. Click **＋ Add server** in the top right, then enter a recognizable name (such as `work`) and the server address (such as `https://control.example.com`).
2. Keep **Log in right after adding** checked and save.
3. Desktop opens a login window and launches the approval page in your browser. Verify that the fingerprint matches and approve the device (if your account uses a confirmation code, paste the code shown on the web page back into the login window).

Once logged in, select a server from the list to view its details below:
- This computer's device key ID, fingerprint, and linked account name.
- Click the **⋯** menu on the right side of the row to open that server's console, make it your default server, switch accounts / register a new key, or **Log out and remove the key**.

:::info Remove server vs. Log out
Choosing **Remove server** from the menu only deletes that address from your local list—it does **not** revoke your device key. If you're sure this computer won't use that server anymore, choose **Log out and remove the key** first.
:::

## Step 2: Save Everyday Services Under "Saved connections"

Switch to **Saved connections** in the left sidebar, click **＋ Add connection**, and fill in a few key fields:

- **Name**: A short name for this shortcut (for example, `my-web`).
- **Public prefix to ask for**: The public URL prefix you'd like; leave it empty to let the server assign a random prefix.
- **Local service port**: The port your local service listens on (for example, `3000`). If your local service runs over `https`, switch the protocol to `https` (self-signed local TLS certificates are not verified by default).
- **Record requests to inspect and replay**: Developing webhooks and want to inspect incoming traffic? Turn this switch on to start capturing requests automatically.
- **When the daemon starts**: Want this tunnel to reconnect automatically whenever your computer reboots and the background daemon starts? Choose `always` or `unless-stopped`.

Once saved, every entry in the list has a **Connect** button—click it once and you're live!

:::tip How do I switch which server a connection opens on?
A saved connection isn't tied to a single server. The **Server to connect through** dropdown at the top of the page follows your default server automatically; if you want to open the same connection on a staging server just this once, switch the dropdown and click **Connect**. Your default server stays untouched.
:::

### Editing or renaming a saved connection
- Open the edit form anytime to change settings or rename a connection.
- If the connection is **currently running**, the name field is locked automatically (to avoid disrupting the live tunnel). Stop it on the **Tunnels** page first, then rename it.

## Step 3: Monitor and Debug on the "Tunnels" Page

Switch to **Tunnels** in the left sidebar to see **every currently running tunnel**—whether you opened it from Desktop, started it with `qalum connect`, or brought it up as part of a stack. Everything stays synced in real time.

From here, every common action takes a single click:
- **Copy address / Open ↗**: Copy the public URL straight to your clipboard or open it in your browser.
- **View live logs**: Select any tunnel and check **Follow logs** to watch live traffic and connection status below.
- **Inspect and replay requests ↗**: Opens the local request inspector in your browser (using an automatic one-time sign-in link, no password needed) so you can check HTTP headers and JSON bodies, replay webhooks, or export HAR files.
- **Stop / Stop all**: Close a tunnel as soon as testing is done. If a tunnel is temporarily reconnecting after a network drop, the list clearly shows the retry count and countdown seconds.

:::tip Next step
If your team keeps shared local configs or a `qalum-compose.yaml` stack file in Git—or if you'd like to control your office computer's tunnels while away from your desk—continue to the next page → **[Advanced Workspaces: Folders, Stacks, and Remote](./folders-stacks-remote)**.
:::
