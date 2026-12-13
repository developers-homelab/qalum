---
sidebar_position: 4
title: Accounts, Permissions & Enterprise SSO (OIDC)
description: Manage local accounts, integrate corporate OIDC single sign-on (Keycloak, Google, and more), configure new-user approval policies, and practice emergency access revocation.
---

# Accounts, Permissions & Enterprise SSO (OIDC)

**What you'll accomplish on this page**: Choose how teammates sign in to the Qalum Web Console, control whether new sign-ins receive accounts automatically or wait for approval, and know how to lock down access immediately if a laptop is lost or someone leaves the company.

## Two Ways to Sign In: Local Accounts vs. Corporate SSO (OIDC)

Out of the box, built-in password sign-in (`identity.localAccounts: true`) is enabled so an administrator can create accounts for teammates right inside the Web Console.

Once your team grows beyond 5–10 people, we recommend integrating your corporate **OIDC identity provider** (such as Keycloak, Microsoft Entra ID, Okta, or Google Workspace). When someone leaves the organization and is disabled in your directory, their Qalum sign-in is blocked automatically.

## Two Ways to Add OIDC (Live in the Console vs. Config File)

Whichever option you pick, start by creating a new application in your identity provider's admin portal and register this Redirect URL:

```text
https://<your-control-host>/v1/console/auth/oidc/callback
```

### Option 1: Add Directly in the Web Console (Fastest—No Restart Needed!)

Sign in to `/console/` as an administrator, open **Settings → System settings → OIDC providers** (requires the `settings:write` permission), and click **Add provider**. Fill in the Issuer URL, Client ID, and Client Secret—Qalum automatically discovers endpoints via `.well-known/openid-configuration` and encrypts the secret at rest with AES-256-GCM. Once saved, it takes effect **immediately with no server restart**. If your IdP is signed by a private corporate CA, you can paste its PEM certificate directly in the form.

### Option 2: Define in `config.yaml` (Ideal for IaC & Strict Secret Policies)

If company policy requires that Client Secrets never be stored in the database, declare the provider in `config.yaml` and inject the secret via an environment variable (when both share the same ID, the config file takes precedence and the provider appears read-only in the console):

```yaml title="config.yaml (identity section example)"
identity:
  localAccounts: true              # Only consider setting to false after confirming SSO works and an admin is active
  registration: approval           # Global default: new users wait for an administrator to approve
  providers:
    - id: corp-sso
      issuer: https://sso.example.com/realms/corp
      clientID: qalum
      # Recommended: inject via env var QALUM__IDENTITY__PROVIDERS__0__CLIENT_SECRET
      registration: auto           # Trusted internal IdP: create accounts automatically
      scopes: ["openid", "profile", "email", "groups"]
      groupsClaim: "realm_access.roles"   # Supports dot notation for nested claims
      allowedGroups: ["engineering", "sre"]
      adminGroups: ["qalum-admins"]
      labels:
        display: "Corporate SSO"
    - id: google
      issuer: https://accounts.google.com
      clientID: "xxxx.apps.googleusercontent.com"
      # When registration is omitted, inherits the global default (approval) above
      labels:
        display: "Google Account"
```

## Controlling Who Gets In and Who Is an Admin

### 1. New Account Registration Policy (`registration`)
You can set a global default and optionally override it per OIDC provider:
- **`auto`**: Anyone authenticated by the IdP who passes your group checks gets an account right away (ideal for a trusted corporate IdP).
- **`approval` (default)**: Creates a pending request that an administrator must approve in the console under **Users & access → Approvals** before the user can access anything (ideal for external accounts or partners).
- **`disabled`**: Turns off self-service account creation (teammates who already have a local account can still link their corporate SSO by signing in once with their existing password).

### 2. Group Sync & Automatic Admin Revocation
- `allowedGroups` / `allowedClaims` are re-checked on every sign-in—remove someone from an allowed group, and they are blocked next time they sign in.
- Matching `adminGroups` / `adminClaim` automatically grants the `admin` role on sign-in and **automatically revokes it** when they leave the group (roles assigned manually by an administrator in the console are never removed automatically).

:::info Lockout Protection
If you turn off password sign-in (`localAccounts: false`), the console blocks disabling or deleting the last active OIDC provider and refuses to remove role-assignment rights from the last administrator—keeping you from accidentally locking yourself out.
:::

## Built-In Roles & Permission Split

Qalum ships with two built-in roles, and you can also define custom roles (such as a read-only `auditor` role) under **Users & access → Roles** in the console:

- **`user` (everyday developer)**: Can manage only **their own** device keys, API keys, linked sign-ins, and active tunnels.
- **`admin` (administrator)**: Can manage all users, approve new registrations, revoke anyone's credentials, force-close tunnels, adjust system settings, and export, archive, or verify the audit trail.

Every permission is evaluated **live against the database on every request** (access tokens live for 5 minutes and never cache permissions), so the moment you suspend an account or remove a role, their very next action is denied!

---

## Incident Playbook: Lost Laptop or Sudden Departure

You can handle either situation from the Web Console or in seconds from your terminal using `qalum admin`:

### Scenario A: A Teammate Lost Their Laptop (Revoke Only That Device)
```bash
# 1. Look up their user ID and the device key ID for that laptop
qalum admin user list
qalum admin devicekey list <user-id>

# 2. Revoke that key with an audit reason (any open tunnels from that laptop close immediately)
qalum admin devicekey revoke <user-id> <key-id> --reason "Lost laptop - emergency revocation"
```

### Scenario B: Employee Departure or Compromised Account (Freeze All Access Immediately)
```bash
# Suspend: immediately closes all active tunnels while keeping keys intact for review or reactivation
qalum admin user suspend <user-id>

# Or permanently delete the account (closes all tunnels; preserves full audit history and revocation records)
qalum admin user delete <user-id>
```

> Tip: Whenever an administrator views another user's source IPs or session history in the console, Qalum logs who looked up whom and when in the audit trail—supporting internal transparency and compliance.
