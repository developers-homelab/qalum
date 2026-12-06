---
sidebar_position: 1
title: Launch Multiple Services with One YAML File
description: Learn how to write a qalum-compose.yaml stack file to organize your backend API, frontend web app, and optional debug tools into a reusable stack that starts in dependency order.
---

# Launch Multiple Services with One YAML File

**What you'll accomplish on this page**: Write your first `qalum-compose.yaml` (called a **stack file**) so you and your team don't have to open three terminals and run `qalum connect` three times in order—one command brings everything up.

## When Should You Use a Stack?

If your codebase only exposes a single web app, a [local config](../cli/team-local-config) (`.qalum/config`) is plenty.
When your codebase runs multiple services together—for example:
- The backend API must **connect first** so the frontend has something to talk to;
- Day-to-day development only needs `api` and `web`, while tracking down a bug occasionally calls for an extra `inspector` debug tunnel;

That's where **Qalum Compose** shines—it works just as intuitively as Docker Compose!

## Write Your First `qalum-compose.yaml`

Create `qalum-compose.yaml` at the root of your code folder (it only holds config—never keys—so it's completely safe to commit to Git):

```yaml title="qalum-compose.yaml"
name: shop

servers:
  staging:
    host: https://control.staging.example.com

currentServer: staging
randomFallback: reject

connections:
  # 1. Backend API (starts first)
  api:
    app: shop-api
    servicePort: 8080

  # 2. Frontend web app (waits until api is connected, and automatically tracks dynamic ports under apps/web)
  web:
    app: shop
    servicePort: auto
    serviceDir: apps/web
    servicePortRange: 5173-5199
    dependsOn: [api]

  # 3. Optional debug tool (stays off by default; starts only when --profile debug is passed)
  inspector:
    app: shop-debug
    servicePort: 9229
    inspect: true
    profiles: [debug]
```

## Four Practical Features to Know

### 1. `dependsOn`: Start in Order, Stop in Reverse
In the example above, `web` depends on `api`. When starting up, Qalum waits until `api` actually enters the "connected" state before opening `web`. When shutting down (`down`), it reverses the order—closing `web` first, then `api`. If you accidentally create a circular dependency, Qalum catches it before starting and won't open any tunnel by mistake.

### 2. `profiles`: Separate "Always On" from "On Demand"
- Services without `profiles` (like `api` and `web`): start automatically whenever you run `qalum compose up`.
- Services with `profiles: [debug]` (like `inspector`): stay out of your way day to day, and start alongside the rest when you pass `--profile debug`.
- If you name a service directly (for example, `qalum compose up inspector`), it starts even if it belongs to a profile—and any services it depends on start first automatically.

### 3. `name` and Tunnel Naming
`name` (lowercase alphanumeric, `-`, or `_`; defaults to the folder name if omitted) automatically prefixes every tunnel in the stack. In the example above, `qalum ps` and Qalum Desktop show the full tunnel names `shop-api` and `shop-web`, so they won't collide with an `api` tunnel from another stack. Inside `qalum compose` commands, you can still refer to them by their short names (`api`, `web`).

### 4. Always in Sync with Qalum Desktop
Stacks are managed centrally by the background `daemon`. Once you bring a stack up in the terminal, open the **Stacks** tab in **Qalum Desktop** and it appears automatically—ready to start or stop with a click!

## Full Field Reference

| Location | Available Fields | Notes |
|---|---|---|
| **Top level** | `name`, `servers`, `currentServer`, `randomFallback`, `connections` (required) | All services started together connect to the same server (resolved in order: `--server` → file `currentServer` → local config's default server) |
| **Per connection** | `app`, `serviceHost`, `servicePort` (required; number or `auto`), `serviceDir`, `servicePortRange`, `serviceProtocol`, `serviceSni`, `serviceTlsVerify`, `randomFallback`, `inspect`, `inspectMaxEntries`, `inspectMaxMB`, `dependsOn`, `profiles` | Does not accept `detach` (use `up -d` instead) or `restart` (stacks are not auto-restored on reboot); misspelled fields are flagged with their file location before anything starts; `${VAR}` variable expansion is not supported |

:::note Built-In Safety Guardrails
Because a stack file may come from an external repository, it has the same protections as a local config: reusing an existing server name with a different host address is rejected, fixed ports with nothing listening are caught before opening (so no empty tunnels are created), and forwarding to a non-local address or enabling request inspection in the file triggers an explicit prompt.
:::

:::tip Next Step
Once your YAML file is ready, learn the five everyday commands for working with your stack → **[Day-to-Day `qalum compose` Commands](./commands)**.
:::
