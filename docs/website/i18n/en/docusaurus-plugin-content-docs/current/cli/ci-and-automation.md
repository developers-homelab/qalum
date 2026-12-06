---
sidebar_position: 7
title: Using Qalum in CI/CD and Automation Scripts
description: Authenticate GitHub Actions, GitLab CI, or scheduled scripts safely using an API key (QALUM_HOST + QALUM_TOKEN) and parse structured JSON output reliably.
---

# Using Qalum in CI/CD and Automation Scripts

**What you'll learn on this page**: How to authenticate without a browser in unattended environments (such as GitHub Actions, GitLab CI, or E2E test containers), capture the allocated public URL, and write reliable scripts that never hang waiting for input.

## Step 1: Create an API Key in the Web Console

CI runners don't have a person at a browser to click Approve, so use an **API key** instead:

1. Sign in to the server's web console and open **My credentials** (or ask an admin to create one under a dedicated machine account).
2. Create a new API key with a recognizable label (such as `github-actions-e2e`).
3. **Copy it immediately into your CI Secrets**—for security, the key is shown only once when created.

## Step 2: Set `QALUM_HOST` and `QALUM_TOKEN` as a Pair

In your script or CI environment variables, **both variables must be set together**:

```bash
export QALUM_HOST="https://control.example.com"
export QALUM_TOKEN="pthk_xxxxxxxxxxxxxxxx"
```

:::info Why do you also have to set `QALUM_HOST`?
It's a safeguard against accidentally leaking credentials: if a machine has both staging and production servers saved, exporting a staging token won't accidentally send it to production. Once `QALUM_HOST` is set, Qalum sends that token only to that exact server—and you **don't need to run `qalum config server add` first**!
:::

## Step 3: Open a Tunnel and Capture the Public URL with `--json`

In automated scripts, pair `--no-interactive` (non-TTY environments already disable prompts automatically, though specifying it makes intent explicit) with `--json`:

```bash title="CI script example: start a background preview tunnel and extract its public URL"
#!/usr/bin/env bash
set -euo pipefail

# 1. Run a preflight check to verify connectivity and credentials
qalum doctor --no-interactive

# 2. Open a one-off background tunnel (without saving config) and capture JSON events
OUT=$(qalum connect ci-preview \
  --app "pr-${PR_NUMBER:-demo}" \
  --service-port 3000 \
  --no-save \
  --random \
  -d \
  --json)

# 3. Extract the allocated public URL from the NDJSON stream with jq
PUBLIC_URL=$(echo "$OUT" | jq -r 'select(.event == "tunnel_established") | .public')
echo "Preview URL: $PUBLIC_URL"

# 4. Run your webhook or external E2E tests...
curl -fsS "$PUBLIC_URL/health"

# 5. Clean up when done
qalum disconnect ci-preview
```

## Reading `--json` Events and Knowing When to Retry

`qalum connect --json` outputs one JSON object per line (NDJSON):

```json
{"event":"state","name":"ci-preview","state":"connecting","retryable":false,"ts":"2026-11-22T10:00:00Z"}
{"event":"tunnel_established","name":"ci-preview","requested":"pr-42","allocated":"pr-42","public":"https://pr-42.tunnel.example.com","local":3000,"state":"connected","retryable":false,"ts":"2026-11-22T10:00:01Z"}
```

When writing retry logic, you don't need brittle string matching on error messages—check two structured fields instead:
- **`retryable`**: Only `true` when the server is temporarily unreachable. Auth failures or taken names are `false` (retrying won't help).
- **Exit code**: `4` means the server is temporarily unreachable and safe to retry; `2` means bad arguments or config; `3` means invalid credentials; `5` means the tunnel name was rejected; `6` means the local test service isn't listening yet (see the full table in the [CLI Quick Reference](./reference)).

## Tips to Keep Scripts from Hanging

- **Always pass `--force` for destructive operations**: In non-interactive mode, removing a connection, deleting a server, or running an admin revoke without `--force` exits immediately with code `2` instead of hanging on a prompt.
- **Pass `--yes` in automated webhook replay scripts**: Run `qalum replay shop 1 --yes` so `POST` confirmation prompts don't fail the script.
- **Headerless table output**: If you parse tables with `awk` or `cut`, add `--no-header` to `qalum ps`, `config server list`, or `config connection list` (though using `--json` with `jq` is even more reliable).
- **Isolate parallel CI jobs**: If multiple concurrent jobs run on the same CI runner, give each job its own temporary `QALUM_CONFIG_HOME` directory so each gets an independent config and background daemon without interfering with one another.
