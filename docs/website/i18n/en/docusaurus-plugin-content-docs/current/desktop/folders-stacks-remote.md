---
sidebar_position: 3
title: "Advanced Workspaces: Folders, Stacks, and Remote"
description: Manage shared local configs in repository folders, start multi-service stacks in one click, and configure Qalum Remote in Qalum Desktop.
---

# Advanced Workspaces: Folders, Stacks, and Remote

**What you'll accomplish on this page**: Share a local config across your team, launch multiple frontend and backend services together as a stack, and turn tunnels on or off remotely—all with simple clicks in Qalum Desktop.

## 1. Folders (Managing Shared Local Configs)

Many teams store a `.qalum/config` file (a **local config**) inside their code folder so every connection the codebase needs is already defined. In Qalum Desktop, you can open those connections right away without switching to a terminal:

1. Open **Folders** in the left sidebar and click **＋ Add folder** to pick the folder you want to work in (the local config's root).
2. If that folder already has a `.qalum/config`, it shows up in the list immediately. If it doesn't, Desktop asks whether you'd like to create a new local config there (the file never stores any keys, so it is safe to commit to Git).
3. Expand the folder to see the connections and servers available in it—each entry is clearly marked **Local config** or **User config** so you know where it comes from.

**Especially handy features:**
- When adding a connection in a folder, you can check **Automatic port** (and optionally set a subdirectory or port range). Even if Vite or Next.js picks a different port next time it starts, the tunnel automatically finds and follows it.
- If two or more local services are listening under the local config's root at once, clicking **Connect** opens a handy picker listing each service's port, PID, and process name—just click the one you want to forward this time.
- While this page is open, Desktop re-reads your config files automatically every 3 seconds, so updates from a teammate's `git pull` appear right away. Clicking **Remove from list** only hides the folder from Desktop and **never** deletes the local config file on disk.

## 2. Stacks (One-Click Multi-Service Launch)

If your repository has a `qalum-compose.yaml` **stack file** describing multiple services with dependencies (for example, opening the API before the frontend), switch to **Stacks** in the left sidebar:

1. Click **＋ Add** and choose your `qalum-compose.yaml` stack file. (If you previously ran `qalum compose up` in a terminal, it will already appear here automatically!)
2. Each stack row displays neatly aligned action buttons on the right:
   - **▶ (green)**: Brings up every connection in the background in dependency order.
   - **▾ (profiles dropdown)**: Want to include optional services (such as `debug`)? Check the profiles you need before starting.
   - **■ (red)**: Stops every connection in reverse dependency order.
   - **⋯ (more menu)**: Choose **Show in file manager** (reveals the file without accidentally launching a default editor), **Copy path**, or **Remove** (takes down the stack's tunnels and unregisters it while leaving the YAML stack file untouched).
3. Expand a stack to start (**▶**) or stop (**■**) individual services one at a time, with each live public URL shown right alongside.

:::note What if you haven't logged in to the stack's server yet?
When you click ▶, if Desktop notices you aren't logged in to that server yet, it opens the login approval window for you automatically. Once approved, click ▶ again to bring the stack up smoothly.
:::

## 3. Remote (Control Tunnels Away from Your Desk)

Sometimes you've already gone home or are visiting a client when you suddenly need to reach a dev service on your office computer. Set up **Qalum Remote** ahead of time, and you can open or close tunnels from any device through your server's web console.

Open **Remote** in the left sidebar and pick your target server. The details panel gives you four key controls:

1. **Pair this computer**: On first setup, click **Pair this computer**. Your browser opens a confirmation page—enter the 8-character code shown in Desktop to complete pairing.
2. **Remote switch**: Turning Remote **On** keeps this computer standing by (the background daemon won't idle down while Remote is active). Turning it **Off** immediately closes every tunnel opened remotely, without affecting tunnels you opened locally.
3. **Saved connections it may operate**:
   - Decide connection by connection whether this server is **Allowed** or **Not allowed** to open and close each saved connection remotely.
   - For safety, connections using **Automatic port** or pointing to cloud internal metadata addresses are automatically locked and cannot be opened remotely.
4. **Allow remote management of connections (off by default)**: Only turn this on if you want to add, edit, or delete connections in this computer's user config directly from the web console. Even when enabled, the web console can only point connections to `localhost` on this machine—never to other hosts on your internal network.

If anything goes wrong with the Remote connection, Desktop displays a plain-English summary right away (such as *"This computer may be offline"* or *"The server revoked the pairing"*), while keeping technical details tucked neatly under an expandable **Details** toggle so you can troubleshoot quickly.
