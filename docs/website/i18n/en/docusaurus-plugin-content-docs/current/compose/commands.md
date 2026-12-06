---
sidebar_position: 2
title: Day-to-Day qalum compose Commands
description: Learn how to use qalum compose up, down, ps, logs, and config to manage multi-service stacks and handle common everyday scenarios.
---

# Day-to-Day `qalum compose` Commands & Tips

**What you'll accomplish on this page**: Get comfortable with all five `qalum compose` commands, and see how Qalum handles everyday situations like not being signed in yet, running multiple local services, or editing your stack file.

:::info Make Sure the Background Daemon Is Running
`qalum compose` is a standalone compose plugin and won't start the background process on its own. If the daemon isn't running yet, start it with `qalum daemon start` (if you enabled start-on-login, it's already waiting quietly in the background).
:::

## Five Core Commands

Run any of these inside the folder containing `qalum-compose.yaml` (or any subfolder inside it)—Qalum automatically walks upward to find the stack file:

### 1. Start the Stack (`up`)

```bash
# Foreground: stream live logs from all services; press Ctrl-C to close every tunnel opened in this run
qalum compose up

# Background (detached), also starting services in the debug profile
qalum compose up -d --profile debug

# Start just one service (its dependencies start first automatically), or target a different server for this run
qalum compose up -d --server prod web
```

**Two thoughtful built-in prompts:**
- **Not signed in to the server in the file yet?** When running in a terminal, you don't need to stop and run `qalum login` separately—`compose up` prints the approval URL right there and opens all your tunnels as soon as you approve!
- **Auto port detection finds multiple local services?** Qalum lists them so you can pick one by number without retyping the command.

### 2. Check Stack Status (`ps`)

```bash
qalum compose ps
```

See every service in the stack file at a glance: its short name, full tunnel name, connection status, and public URL.

### 3. Follow Merged Logs Across Services (`logs`)

```bash
# View logs from all services together (each line is prefixed with the service name)
qalum compose logs

# Stream live logs from two specific services
qalum compose logs -f api web
```

### 4. Shut Everything Down (`down`)

```bash
# Close all tunnels in reverse dependency order (whether started from the CLI or Qalum Desktop)
qalum compose down

# If you recently removed a service from the YAML, also clean up any lingering old tunnels (orphans)
qalum compose down --remove-orphans
```

`down` only closes the tunnels—it **does not** delete your `qalum-compose.yaml`, and the stack stays in your Qalum Desktop list ready to start again anytime.

### 5. Validate Your YAML (`config`)

```bash
qalum compose config
```

Especially handy right after writing a new stack file or as a CI check: it asks the background daemon to validate syntax, dependency order, and fields, then prints the resolved result **without registering the stack or opening any tunnels**.

---

## Two Small Gotchas to Watch For

### Gotcha 1: Where Does `-f` Go When Specifying Another File?
If you keep a separate file for testing, such as `staging.yaml`, pass `-f` or `--file`:
```bash
qalum compose -f staging.yaml up -d
```
The one place to watch out is **`logs`**: a `-f` **after** `logs` means `--follow` (stream logs), so place the file path **before** `logs`, or use `--file` instead:
```bash
qalum compose -f staging.yaml logs -f web
# or
qalum compose logs --file staging.yaml -f web
```

### Gotcha 2: Changing the `name` Field in the File
Whenever you update connection settings or ports, simply re-running `up` applies your new file right away. The one exception is renaming the top-level **`name`** field: because the previously registered name no longer matches, Qalum will prompt you to click **Remove** in Qalum Desktop's stack menu (or remove the old registration via the Daemon API) before bringing it up again.
