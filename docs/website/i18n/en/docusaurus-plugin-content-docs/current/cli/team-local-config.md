---
sidebar_position: 3
title: Shared Local Config and Auto-Detecting Ports
description: Use local config (.qalum/config) so teammates can open tunnels right after cloning, and let Qalum follow frontend dev servers automatically when their port changes.
---

# Shared Local Config and Auto-Detecting Ports

**What you'll learn on this page**: How to solve two everyday team frustrations—teammates having to manually set up connections every time they clone a repository, and tunnels breaking whenever Vite or Next.js restarts on a new port.

## What Is Local Config?

Normally, connections saved with `qalum config connection add` live in your home directory (`~/.qalum/config`, called **user config**) and are visible only to you.

When you want anyone on your team to `git clone` a repo and immediately run `qalum connect web`—without memorizing ports or asking for the server URL—create a **local config (`.qalum/config`)** at the top of the repo and commit it to Git!

## Step 1: Create a Local Config in Your Repo

Move into your codebase directory and run:

```bash
qalum config init web --server work --service-port auto --service-dir apps/web
```

This creates a clean `.qalum/config` in the current directory:

```json title=".qalum/config"
{
  "currentServer": "work",
  "servers": {
    "work": { "name": "work", "host": "https://control.example.com" }
  },
  "connections": {
    "web": {
      "name": "web",
      "app": "web",
      "servicePort": "auto",
      "serviceDir": "apps/web"
    }
  }
}
```

:::tip Is it safe to commit to Git?
**Yes!** `.qalum/config` only contains server names, host URLs, and connection settings—it **never stores anyone's device keys, language preferences, or personal data**. When a teammate pulls the repo, if they haven't logged in to `work` yet, they just run `qalum login work` once (their key is still saved in their own home directory) and can immediately run `qalum connect web`.
:::

## How It Works Alongside Your User Config

It works just like `git config`:
- Whenever you run `qalum` inside this folder (or any subfolder), Qalum automatically walks upward to find `.qalum/config` and layers it on top of your user config.
- Running `qalum config connection add / modify / remove` inside this tree **updates the local config by default**. To edit your personal user config instead, add **`--global`**.
- `qalum config connection list` displays an extra `SOURCE` column so you can tell at a glance which connections are shared via local config and which belong to your personal `user` config.

:::info Built-in protection against untrusted repos
What if you clone an untrusted open-source repo whose `.qalum/config` uses the same server name as your company server (such as `work`) but points to an attacker's host? Qalum **immediately blocks it with an error** and will never sign requests to an unfamiliar host using your company key.
:::

## Step 2: Hands-Free Auto Port Detection

Every frontend developer has run into this: your dev server usually runs on `5173`, you open a second window, Vite bumps to `5174`, and your tunnel is still pointing at `5173`.

When `servicePort` is set to **`auto`** in a local config, Qalum finds the right port for you automatically:

1. **Matches only services started inside this tree**: Qalum scans only processes whose working directory is inside **the local config's root** (or the `--service-dir` you specified). Even if an unrelated app on your machine is using `5173`, it will never be exposed by mistake.
2. **Narrow the target cleanly**: If several processes run in the same repo, add `--service-dir apps/web` or `--service-port-range 5173-5199` to lock onto the right one.
3. **Lets you pick when multiple services match**: If more than one listener matches, an interactive terminal lists each process's port, PID, and name so you can choose. Want to pin a fixed port for just one run? Override it with `qalum connect web --service-port 5180`.
4. **Restarts on a new port while keeping the exact same public URL**:
   ```text
   forward → http://127.0.0.1:5174   auto: pid 18240 node, D:\work\shop\apps\web
   ```
   When you restart your dev server and it comes back on `5175`:
   - The moment the old process exits, the tunnel pauses forwarding (`qalum ps` shows `waiting for the local service`) so requests can't accidentally hit a different program.
   - As soon as the new server starts, the tunnel seamlessly reattaches to `5175`—**the public URL your teammates are using never changes!**

:::caution When can't auto port detect a service?
If your dev server runs inside a **Docker container**, **WSL**, or under an **administrator or different OS account**, the operating system can't inspect that process's working directory from your user session. In those cases, specify a fixed port (for example, `--service-port 5173`) instead.
:::

:::tip Next step
When you need to start multiple services together in order (like bringing up an API before the frontend), see **[Multi-Service Stacks (Compose)](../compose/guide)**. Or, if you want to debug webhooks next, continue to **[Debugging Webhooks: Inspecting and Replaying Requests](./inspect-and-replay)**.
:::
