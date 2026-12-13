---
sidebar_position: 7
title: Web Console Operations
description: Navigation, tunnels, access management, settings, and appearance in Qalum 0.9.1.
---

# Web Console Operations

Sign in at `/console/`. In `v0.9.1`, navigation is grouped into **My workspace** and **Administration**. Administrative entries depend on your current permissions. On mobile, open navigation with the header menu button.

## My workspace

| Entry | Actions |
|---|---|
| My tunnels | View your live tunnels, copy public URLs, and close tunnels |
| Device & API keys | Switch credential categories; inspect devices and create or revoke API keys. Save a new key immediately because it is shown once |
| Approve device sign-in | Verify the device and fingerprint from `qalum login` before approving or rejecting it |
| Remote tunnel control | Open or close tunnels on paired devices that permit remote operations |
| Account & password | Manage your account, password, and external identities |

New API keys are bound to their creator's current authority. Suspending the creator or removing required permissions restricts subsequent key validation. Migrated keys retain their recorded mode.

## Administration

| Entry | Actions |
|---|---|
| Live connections | Inspect the current node's tunnels; search users, URLs, devices, or IPs and filter by source device |
| Session history | Review past connections and end reasons; filter all, open, or ended sessions |
| Users & access | Manage Users, Approvals, Roles, Permissions, and Changes in separate tabs |
| Remote pairings | Manage server-side Remote device pairings |
| Audit log | Filter by time, account, or event type; export, verify, or archive with the required permissions |
| Settings | Switch Personal settings and System settings; inspect each setting's source and editability |

Search, sorting, and session-status filters apply to loaded records. Select **Load more** to include additional results. Closing a tunnel stops its public URL and releases its prefix; saved device settings remain, and the client does not automatically reconnect.

## Common paths

- Account approval: **Users & access → Approvals**.
- Role assignments and definitions: **Users & access → Roles / Permissions**. Manual and SSO claim origins are independent; revoking one preserves the other.
- OIDC: **Settings → System settings → OIDC providers**. Deployment-provided entries are read-only and must be changed in deployment configuration.
- Appearance: use the existing header appearance control. Daylight preview stays inside that menu, with distinct dawn and dusk transitions; it does not affect tunnels or authorization.

Administrators should have audit access. If access is still denied after upgrading from `v0.9.0`, confirm that the new migrator completed and the server uses the correct application login. See [maintenance and upgrades](./maintenance).
