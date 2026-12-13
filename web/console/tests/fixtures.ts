import { expect, type Page, type TestInfo } from '@playwright/test'
import type { DaylightChoice } from '../src/appearance'

export const appearanceKey = 'qalum.console.appearance'
export const userPermissions = ['devicekeys:read', 'devicekeys:revoke', 'apikeys:create', 'apikeys:read', 'apikeys:revoke', 'tunnels:read', 'tunnels:close', 'identities:bind', 'devicekeys:settings', 'devicekeys:create']
export const adminPermissions = [...userPermissions, 'devicekeys:read.any', 'devicekeys:revoke.any', 'apikeys:read.any', 'apikeys:revoke.any', 'tunnels:read.any', 'tunnels:close.any', 'users:create', 'users:read', 'users:write', 'users:suspend', 'users:delete', 'users:approve', 'roles:assign', 'audit:read', 'audit:export']
export const readerPermissions = ['tunnels:read', 'tunnels:read.any', 'users:read', 'devicekeys:read', 'apikeys:read']
export const principal = { id: 'person-1', issuer: 'local', subject: 'morgan', display_name: 'Morgan Chen', email: 'morgan@example.test', roles: ['admin'], status: 'active' }
export const anotherUser = { ...principal, id: 'person-2', subject: 'alex', display_name: 'Alex Rivera', roles: ['user'] }
const created = '2026-09-10T01:30:00Z'
export const connections = ['harbor', 'preview', 'api', 'docs'].map((name, index) => ({
  session_id: `session-${index}`, principal_id: principal.id, principal_name: principal.display_name,
  credential_id: `device-${index}`, credential_label: ['Studio Mac', 'Build runner', 'Lab server', 'Laptop'][index],
  prefix: name, public_host: `${name}.qalum.example.test`, client_address: '192.0.2.12',
  client_address_trusted: index === 1, started_at: new Date(Date.parse(created) + index * 60_000).toISOString(),
  elapsed_seconds: 3650 - index * 60, bytes_in: 128_000, bytes_out: 234_000, requests: 127 + index,
}))
// The device key holds connections[1]'s channel; the API key holds none.
export const deviceKey = { id: 'device-1', kind: 'device', hostname: 'studio-mac', label: 'Studio Mac', fingerprint: 'SHA256:w9pKJ3J0EXAMPLE7hvAZb1L5Bi35JyTtWMl8s', registered_from: '192.0.2.12', created_at: created, last_used_at: created, connected: true }
export const apiKey = { id: 'api-1', kind: 'api', label: 'Deploy runner', created_at: created, last_used_at: created, connected: false }
// The login ran where the viewer is, so the approval page shows no warning.
export const pendingDevice = {
  handle: 'pending-device-1', status: 'pending', hostname: 'travel-laptop', fingerprint: deviceKey.fingerprint,
  client_address: '192.0.2.12', client_address_trusted: false, viewer_address: '192.0.2.12',
  confirmation_required: false, created_at: created, expires_at: '2027-01-01T00:00:00Z',
}
// Two records as the audit page reads them: an administrator suspending
// somebody, and that somebody's earlier login.
export const auditEvents = [
  { seq: 42, id: 'evt_suspend', occurred_at: '2026-09-10T02:00:00Z', event_type: 'principal_suspended', principal_id: anotherUser.id, detail: { actor_id: principal.id, actor_subject: principal.subject, self: false, reason: 'left the team' } },
  { seq: 41, id: 'evt_login', occurred_at: '2026-09-10T01:45:00Z', event_type: 'console_login', principal_id: anotherUser.id, detail: { session_id: 'console-7', client_address: '192.0.2.40', address_trusted: false } },
]
// The permission definitions as GET /admin/permissions answers (AUTH-074).
export const permissionDefs = [
  ['tunnels:read', 'tunnels', 'own'], ['tunnels:read.any', 'tunnels', 'any'], ['tunnels:close', 'tunnels', 'own'], ['tunnels:close.any', 'tunnels', 'any'],
  ['apikeys:create', 'apikeys', 'own'], ['apikeys:read', 'apikeys', 'own'], ['apikeys:revoke', 'apikeys', 'own'], ['apikeys:read.any', 'apikeys', 'any'], ['apikeys:revoke.any', 'apikeys', 'any'],
  ['devicekeys:create', 'devicekeys', 'own'], ['devicekeys:read', 'devicekeys', 'own'], ['devicekeys:revoke', 'devicekeys', 'own'], ['devicekeys:settings', 'devicekeys', 'own'], ['devicekeys:read.any', 'devicekeys', 'any'], ['devicekeys:revoke.any', 'devicekeys', 'any'],
  ['users:create', 'users', 'any'], ['users:read', 'users', 'any'], ['users:write', 'users', 'any'], ['users:suspend', 'users', 'any'], ['users:delete', 'users', 'any'], ['users:approve', 'users', 'any'],
  ['users.permissions:write', 'users', 'any'],
  ['roles:assign', 'roles', 'any'], ['roles.permissions:write', 'roles', 'system'], ['roles:write', 'roles', 'system'], ['identities:bind', 'identities', 'own'],
  ['remote:enable', 'remote', 'own'], ['remote:use', 'remote', 'own'], ['remote:manage', 'remote', 'system'],
  ['audit:read', 'audit', 'system'], ['audit:export', 'audit', 'system'], ['settings:write', 'settings', 'system'],
].map(([name, group, scope]) => ({ name, group, scope, parent: name === 'tunnels:close' ? 'tunnels:read' : '', allowed_providers: [] as string[], enabled: true }))
// Role changes as the roles page reads them from the audit trail: an
// administrator's removal, and an assignment a sign-in claim made.
export const roleChangeEvents = [
  { seq: 52, id: 'evt_revoked', occurred_at: '2026-11-23T06:32:18Z', event_type: 'role_revoked', principal_id: anotherUser.id, detail: { role: 'admin', actor_id: principal.id, actor_subject: principal.subject, self: false } },
  { seq: 51, id: 'evt_claim', occurred_at: '2026-11-23T03:20:42Z', event_type: 'role_granted', principal_id: anotherUser.id, detail: { role: 'admin', source: 'claim' } },
]
export const identity = { id: 'identity-1', issuer: 'https://identity.example.test/a-long-organization-name', subject: 'morgan@example.test', email: 'morgan@example.test', created_at: created }

// Remote (RM-060). The default permission sets above stay without the remote
// permissions, so every existing page keeps the navigation it had.
export const remoteUserPermissions = [...userPermissions, 'remote:enable', 'remote:use']
export const remoteAdminPermissions = [...adminPermissions, 'remote:enable', 'remote:use', 'remote:manage']
/** RM-080: remote:configure adds, changes and removes a device's connections. */
export const remoteConfigurePermissions = [...remoteUserPermissions, 'remote:configure']
const seen = '2026-11-22T03:00:00Z'
export const remotePairingCode = 'ABCD-EFGH'
type Json = Record<string, any>
/** Three devices: one online and synced with a closed connection of a local
 * config, one of the user config started locally and one whose name is assigned at open time; one
 * offline; one online but not yet synced. A fresh copy per test. */
export function remoteDevices(): Json[] {
  return [
    {
      id: 'rd_devbox', hostname: 'devbox', status: 'active', online: true, synced: true, node: 'harbor-tpe-01', last_seen_at: seen, created_at: created,
      device_key: { id: 'device-1', label: 'Studio Mac', hostname: 'devbox', fingerprint: deviceKey.fingerprint },
      connections: [
        { id: 'c_web', name: 'web', scope: 'local', dir: 'shop', version: 'v1', target: 'localhost:3000', prefix: 'shop-web', state: 'closed', origin: '', instance_id: '', public_url: '', expected_url: 'https://shop-web.qalum.example.test' },
        { id: 'c_nas', name: 'nas', scope: 'global', dir: '', version: 'v7', target: '192.168.1.20:5000', prefix: 'nas', state: 'running', origin: 'local', instance_id: 'inst-nas-1', public_url: 'https://nas.qalum.example.test', expected_url: 'https://nas.qalum.example.test',
          settings: { name: 'nas', app: 'nas', service_host: '192.168.1.20', service_port: 5000, service_protocol: 'http', service_sni: 'localhost', service_tls_verify: false, detach: false, inspect: false, inspect_max_entries: 0, inspect_max_mb: 0, restart: 'always' } },
        { id: 'c_api', name: 'api', scope: 'local', dir: 'shop', version: 'v3', target: 'localhost:8080', prefix: '', state: 'closed', origin: '', instance_id: '', public_url: '', expected_url: '' },
      ],
    },
    {
      id: 'rd_laptop', hostname: 'travel-laptop', status: 'active', online: false, synced: false, last_seen_at: '2026-11-20T08:00:00Z', created_at: created,
      device_key: { id: 'device-2', label: 'Laptop', hostname: 'travel-laptop', fingerprint: 'SHA256:laptopEXAMPLEc3Rhb6dhYmNkZWZnaGlqa2xt' },
    },
    {
      id: 'rd_build', hostname: 'build-box', status: 'active', online: true, synced: false, node: 'harbor-tpe-01', last_seen_at: seen, created_at: created,
      device_key: { id: 'device-3', label: 'Build runner', hostname: 'build-box', fingerprint: 'SHA256:buildEXAMPLEd2VsbG9ub3RoaW5naGVyZQ' },
    },
  ]
}
/** A pairing waiting for its code, for an account with a local password. */
export function remotePairing(): Json {
  return {
    device_id: 'rd_new', hostname: 'devbox', status: 'pending', pairing_version: 1,
    created_at: '2026-11-22T02:55:00Z', expires_at: '2026-11-22T03:05:00Z',
    device_key: { id: 'device-1', label: 'Studio Mac', hostname: 'devbox', fingerprint: deviceKey.fingerprint, registered_from: '192.0.2.12' },
    needs_password: true, reauth_ok: true,
  }
}
export const thirdUser = { ...anotherUser, id: 'person-3', subject: 'sam', display_name: 'Sam Okafor' }
export function remoteAdminDevices(): Json[] {
  return [
    { id: 'rd_devbox', principal_id: principal.id, principal_name: principal.display_name, hostname: 'devbox', status: 'active', online: true, last_seen_at: seen, created_at: created },
    { id: 'rd_laptop', principal_id: principal.id, principal_name: principal.display_name, hostname: 'travel-laptop', status: 'active', online: false, last_seen_at: '2026-11-20T08:00:00Z', created_at: created },
    { id: 'rd_old', principal_id: anotherUser.id, principal_name: anotherUser.display_name, hostname: 'old-runner', status: 'revoked', online: false, last_seen_at: '2026-06-01T00:00:00Z', created_at: created },
  ]
}
/** What the next open or close answers: done, failed, unknown, pending (202,
 * then pendingPolls more 202s from the op before it is done), or changed (409
 * connection_changed). */
export type RemoteOpAnswer = 'done' | 'failed' | 'unknown' | 'pending' | 'changed'
function remoteState() {
  return {
    devices: remoteDevices(),
    pairing: remotePairing() as Json | null,
    attemptsLeft: 5,
    /** Forces the next confirmation's answer. */
    confirmAnswer: '' as '' | 'reauth_required' | 'expired',
    opAnswer: 'done' as RemoteOpAnswer,
    /** The code and message a failed answer carries: one of the device's
     * result codes (pkg/protocol RemoteErr*). */
    opFailure: { code: 'failed', message: 'the tunnel did not come up (failed)' },
    pendingPolls: 1,
    opDelayMs: 0,
    /** What the next create, update or delete answers: done when null, or
     * failed with this device result code and message (RM-081). */
    configFailure: null as null | { code: string; message: string },
    ops: new Map<string, { op: Json; polls: number }>(),
    policy: 'deny' as 'allow' | 'deny',
    /** Accounts, two to a page, so the list offers "load more". */
    users: [{ principal, access: 'allow' }, { principal: anotherUser, access: 'follow' }, { principal: thirdUser, access: 'deny' }] as Array<{ principal: typeof principal; access: string }>,
    adminDevices: remoteAdminDevices(),
  }
}

/** remoteRoute answers the Remote endpoints of Appendix A, statefully enough
 * for the flows. It resolves false for a path it does not know. */
async function remoteRoute(remote: ReturnType<typeof remoteState>, method: string, path: string, url: URL, body: Json, send: (json: unknown, status?: number) => Promise<true>): Promise<boolean> {
  const effective = (access: string) => (access === 'follow' ? remote.policy : access)
  const userRow = (u: { principal: typeof principal; access: string }) => ({ principal: u.principal, access: u.access, effective: effective(u.access), source: u.access === 'follow' ? 'default' : 'account' })
  const finish = (op: Json, outcome: 'done' | 'failed' | 'unknown') => {
    const device = remote.devices.find((d) => d.id === op.device_id)
    const conn = device?.connections?.find((c: Json) => c.id === op.connection_id)
    op.finished_at = '2026-11-22T03:01:00Z'
    op.state = outcome
    if (outcome === 'failed') Object.assign(op, remote.opFailure)
    if (outcome !== 'done' || !conn) return op
    if (op.action === 'open') {
      Object.assign(conn, { state: 'running', origin: 'remote', instance_id: `inst-${conn.id}-2`, public_url: conn.expected_url || `https://${conn.name}-k3x9.qalum.example.test` })
      op.public_url = conn.public_url
      op.instance_id = conn.instance_id
    } else {
      Object.assign(conn, { state: 'closed', origin: '', instance_id: '', public_url: '' })
    }
    return op
  }
  let m: RegExpMatchArray | null
  if (path === '/me/remote/devices' && method === 'GET') {
    return send({ devices: remote.devices.map((d) => (d.online && d.synced ? d : { ...d, connections: undefined })) })
  }
  if ((m = path.match(/^\/me\/remote\/devices\/([^/]+)$/)) && method === 'DELETE') {
    const id = decodeURIComponent(m[1])
    remote.devices = remote.devices.map((d) => (d.id === id ? { ...d, status: 'revoked', online: false, synced: false, connections: undefined } : d))
    return send({ revoked: id })
  }
  if ((m = path.match(/^\/me\/remote\/devices\/([^/]+)\/connections\/([^/]+)\/(open|close)$/)) && method === 'POST') {
    const [deviceId, connId, action] = [m[1], m[2], m[3]].map(decodeURIComponent)
    if (remote.opDelayMs) await new Promise((done) => setTimeout(done, remote.opDelayMs))
    const conn = remote.devices.find((d) => d.id === deviceId)?.connections?.find((c: Json) => c.id === connId)
    if (!conn) return send({ error: 'not_found', message: 'no such connection' }, 404)
    const known = remote.ops.get(body.op_id)
    if (known) return send({ op: known.op }, known.op.state === 'pending' ? 202 : 200)
    if (remote.opAnswer === 'changed') {
      conn.version = `${conn.version}-changed`
      return send({ error: 'connection_changed', message: 'the connection changed since it was read; refresh and try again' }, 409)
    }
    const op: Json = { op_id: body.op_id, device_id: deviceId, connection_id: connId, action, state: 'pending', code: '', message: '', public_url: '', instance_id: '', created_at: '2026-11-22T03:00:30Z', finished_at: '' }
    remote.ops.set(body.op_id, { op, polls: remote.pendingPolls })
    if (remote.opAnswer === 'pending') return send({ op }, 202)
    return send({ op: finish(op, remote.opAnswer) })
  }
  // RM-080..RM-082: a connection of the user config added, changed or removed.
  if (((m = path.match(/^\/me\/remote\/devices\/([^/]+)\/connections$/)) && method === 'POST') ||
    ((m = path.match(/^\/me\/remote\/devices\/([^/]+)\/connections\/([^/]+)$/)) && (method === 'PUT' || method === 'DELETE'))) {
    const deviceId = decodeURIComponent(m[1])
    const connId = m[2] ? decodeURIComponent(m[2]) : ''
    const device = remote.devices.find((d) => d.id === deviceId)
    if (!device?.online || !device.synced) return send({ error: 'device_offline', message: 'the device is not online' }, 409)
    if (!device.manage_connections) return send({ error: 'manage_disabled', message: 'the device does not let this server change its connections' }, 409)
    const action = method === 'POST' ? 'create' : method === 'PUT' ? 'update' : 'delete'
    const conns: Json[] = device.connections ?? []
    const conn = conns.find((c) => c.id === connId)
    if (action !== 'create' && (!conn || conn.version !== body.config_version)) return send({ error: 'connection_changed', message: 'the connection has changed; refresh' }, 409)
    const name = action === 'create' ? body.settings.name : conn!.name
    if (action === 'create' && conns.some((c) => c.scope === 'global' && c.name === name)) return send({ error: 'connection_exists', message: 'the device already has a connection of that name' }, 409)
    const op: Json = { op_id: body.op_id, device_id: deviceId, connection_id: connId, connection_name: name, action, state: 'done', code: '', message: '', public_url: '', instance_id: '', created_at: '2026-11-22T03:00:30Z', finished_at: '2026-11-22T03:00:31Z' }
    if (remote.configFailure) {
      Object.assign(op, { state: 'failed', ...remote.configFailure })
      return send({ op })
    }
    const target = (s: Json) => `${s.service_host || '127.0.0.1'}:${s.service_port}`
    if (action === 'create') {
      conns.push({ id: `c_${name}`, name, scope: 'global', dir: '', version: 'v1', target: target(body.settings), prefix: body.settings.app, state: 'closed', origin: '', instance_id: '', public_url: '', expected_url: '', settings: body.settings })
      device.connections = conns
    } else if (action === 'update') {
      Object.assign(conn!, { settings: body.settings, target: target(body.settings), prefix: body.settings.app, version: `${conn!.version}-2` })
    } else {
      device.connections = conns.filter((c) => c.id !== connId)
    }
    return send({ op })
  }
  if ((m = path.match(/^\/me\/remote\/devices\/([^/]+)\/ops\/([^/]+)$/)) && method === 'GET') {
    const entry = remote.ops.get(decodeURIComponent(m[2]))
    if (!entry) return send({ error: 'not_found', message: 'no such operation' }, 404)
    if (entry.op.state === 'pending' && entry.polls > 0) {
      entry.polls--
      return send({ op: entry.op }, 202)
    }
    if (entry.op.state === 'pending') finish(entry.op, 'done')
    return send({ op: entry.op })
  }
  if ((m = path.match(/^\/me\/remote\/pairings\/([^/]+)(\/confirm)?$/))) {
    const id = decodeURIComponent(m[1])
    const p = remote.pairing
    if (!p || p.device_id !== id) return send({ error: 'not_found', message: 'no such pairing' }, 404)
    if (method === 'GET' && !m[2]) return send({ pairing: p })
    if (method !== 'POST' || !m[2]) return send({ error: 'method_not_allowed', message: 'method not allowed' }, 405)
    if (p.status !== 'pending' || remote.confirmAnswer === 'expired') {
      p.status = 'expired'
      return send({ error: 'expired', message: 'this pairing has expired' }, 410)
    }
    if (remote.confirmAnswer === 'reauth_required') return send({ error: 'reauth_required', message: 'sign in again to confirm a pairing' }, 403)
    if (p.needs_password && body.password !== currentPassword) return send({ error: 'wrong_password', message: 'the password is not correct' }, 403)
    if (body.code !== remotePairingCode) {
      remote.attemptsLeft--
      if (remote.attemptsLeft <= 0) {
        p.status = 'expired'
        return send({ error: 'expired', message: 'too many wrong codes' }, 410)
      }
      return send({ error: 'bad_code', message: 'the code does not match', attempts_left: remote.attemptsLeft }, 400)
    }
    p.status = 'active'
    return send({ pairing: p })
  }
  if (path === '/admin/remote/policy' && method === 'GET') return send({ default: remote.policy })
  if (path === '/admin/remote/policy' && method === 'PUT') {
    const revoked = remote.policy === 'allow' && body.default === 'deny' ? 2 : 0
    remote.policy = body.default
    return send({ default: remote.policy, revoked_pairings: revoked })
  }
  if (path === '/admin/remote/users' && method === 'GET') {
    const start = url.searchParams.get('cursor') === 'users-2' ? 2 : 0
    const rows = remote.users.slice(start, start + 2).map(userRow)
    return send({ default: remote.policy, users: rows, next_cursor: start + 2 < remote.users.length ? 'users-2' : '' })
  }
  if ((m = path.match(/^\/admin\/users\/([^/]+)\/remote$/)) && method === 'PUT') {
    const id = decodeURIComponent(m[1])
    const user = remote.users.find((u) => u.principal.id === id)
    if (!user) return send({ error: 'not_found', message: 'no such user' }, 404)
    const before = effective(user.access)
    user.access = body.access
    return send({ principal_id: id, access: user.access, effective: effective(user.access), revoked_pairings: before === 'allow' && effective(user.access) === 'deny' ? 1 : 0 })
  }
  if (path === '/admin/remote/devices' && method === 'GET') {
    const before = url.searchParams.get('seen_before')
    const rows = before ? remote.adminDevices.filter((d) => Date.parse(d.last_seen_at) < Date.parse(before)) : remote.adminDevices
    return send({ devices: rows, next_cursor: '' })
  }
  if ((m = path.match(/^\/admin\/remote\/devices\/([^/]+)$/)) && method === 'DELETE') {
    const id = decodeURIComponent(m[1])
    remote.adminDevices = remote.adminDevices.filter((d) => d.id !== id)
    return send({ deleted: id })
  }
  return false
}

export interface MockOptions { signedIn?: boolean; permissions?: string[]; pollSeconds?: number; empty?: boolean; noPassword?: boolean }

/** A setting as GET /settings answers it (DESIGN.qalum-settings.md). */
function settingOf(name: string, group: string, kind: string, apply: string, providers: string[], layers: Record<string, string>, extra: Json = {}) {
  const chain = ['user', 'global', 'config', 'default'].filter((p) => providers.includes(p))
    .map((p) => ({ provider: p, value: layers[p] ?? '', has: p in layers, ...(p === 'config' && 'config' in layers ? { source: 'file' } : {}) }))
  const winner = chain.find((l) => l.has)
  return { name, group, kind, apply, providers, value: winner?.value ?? '', has_value: !!winner, provider: winner?.provider ?? '', secret: false, locked: false, writable: false, chain, ...extra }
}

/** settingsModel is a small, mutable stand-in for the server's settings: the
 * personal confirmation code and Remote result, and a few system settings
 * from each kind of provider. */
export function settingsModel() {
  const values = {
    user: { 'identity.deviceLoginConfirmation': {} as Record<string, string>, 'remote.access': {} as Record<string, string> },
    global: { 'console.pollInterval': {} as Record<string, string>, 'identity.registration': {} as Record<string, string>, 'tunnels.gracePeriod': {} as Record<string, string> },
  }
  const domains = [{ index: 0, provider: 'config', fields: { id: 'main', host: 'tunnel.example.test', default: 'true', reservedLabels: '' }, writable: false }] as Json[]
  return {
    values, domains,
    body(scope: 'user' | 'global', perms: string[]) {
      if (scope === 'user') {
        const settings = [
          settingOf('identity.deviceLoginConfirmation', 'security', 'bool', 'next_approval', ['user', 'global', 'default'],
            { default: 'false', ...values.user['identity.deviceLoginConfirmation'] }, { writable: perms.includes('devicekeys:settings') }),
        ]
        if (perms.includes('remote:enable') || perms.includes('remote:use')) {
          settings.push(settingOf('remote.access', 'remote', 'enum', 'immediately', ['user', 'global', 'default'],
            { default: 'deny', global: 'allow', ...values.user['remote.access'] }, { enum: ['allow', 'deny'], managed_by: 'remote' }))
        }
        return { scope, settings, lists: [], next_index: {} }
      }
      const settings = [
        settingOf('console.pollInterval', 'console', 'duration', 'next_request', ['global', 'config', 'default'], { default: '5s', ...values.global['console.pollInterval'] }, { writable: true }),
        settingOf('console.enabled', 'console', 'bool', 'restart', ['config', 'default'], { default: 'true' }),
        settingOf('identity.registration', 'identity', 'enum', 'next_sign_in', ['global', 'config', 'default'], { default: 'approval', ...values.global['identity.registration'] }, { enum: ['approval', 'auto', 'disabled'], writable: true }),
        settingOf('identity.localAccounts', 'identity', 'bool', 'restart', ['config', 'default'], { default: 'true' }),
        settingOf('tunnels.gracePeriod', 'tunnels', 'duration', 'immediately', ['global', 'config', 'default'], { default: '1m', ...values.global['tunnels.gracePeriod'] }, { writable: true }),
        settingOf('control.host', 'tunnels', 'string', 'restart', ['config', 'default'], { config: 'control.example.test', default: 'control.example.com' }),
        settingOf('limits.maxRequestBody', 'limits', 'size', 'next_request', ['global', 'config', 'default'], { default: '32MiB' }, { writable: true }),
        settingOf('audit.retention', 'audit', 'duration', 'next_run', ['global', 'config', 'default'], { default: '8760h' }, { writable: true }),
        settingOf('server.listen', 'deployment', 'string', 'restart', ['config', 'default'], { config: ':8080', default: ':8080' }),
        settingOf('database.url', 'deployment', 'string', 'restart', ['config', 'default'], {}, { secret: true, value: '' }),
      ]
      const domainFields = ['id', 'host', 'default', 'reservedLabels'].map((f) =>
        settingOf(`domains.<n>.${f}`, 'tunnels', f === 'default' ? 'bool' : f === 'reservedLabels' ? 'list' : 'string', 'immediately', ['global', 'config', 'default'], {}, { writable: true }))
      return {
        scope, settings: perms.includes('settings:write') ? settings : [],
        lists: perms.includes('settings:write') ? [{ name: 'domains', group: 'tunnels', fields: domainFields, items: domains, writable: true }] : [],
        next_index: { domains: domains.reduce((n, d) => Math.max(n, (d.index as number) + 1), 0) },
      }
    },
    put(scope: 'user' | 'global', changes: Record<string, string | null>) {
      for (const [name, value] of Object.entries(changes)) {
        const m = /^domains\.(\d+)\.(\w+)$/.exec(name)
        if (m) {
          const index = Number(m[1])
          let item = domains.find((d) => d.index === index)
          if (!item) { item = { index, provider: 'global', fields: {}, writable: true }; domains.push(item) }
          if (value === null) delete item.fields[m[2]]
          else item.fields[m[2]] = value
          if (!Object.keys(item.fields).length) domains.splice(domains.indexOf(item), 1)
          continue
        }
        const layer = (values[scope] as Record<string, Record<string, string>>)[name]
        if (!layer) continue
        if (value === null) delete layer[scope]
        else layer[scope] = value
      }
    },
  }
}
/** The current password the account-page mock accepts; anything else is 403. */
export const currentPassword = 'correct-horse-battery-staple'
export async function mockConsole(page: Page, options: MockOptions = {}) {
  const state = { signedIn: options.signedIn ?? true, failures: new Map<string, number>(), calls: [] as string[], bodies: new Map<string, unknown>(), created: false, failKeysAfterCreate: false, remote: remoteState(), settings: settingsModel(), roleGrants: { admin: [...adminPermissions], user: [...userPermissions] } as Record<string, string[]>, userGrants: {} as Record<string, string[]>, customRoles: [] as Array<{ name: string; description: string }> }
  const perms = options.permissions ?? adminPermissions
  const session = { access_token: 'test-access-token', token_type: 'Bearer', expires_in: 300, principal, poll_interval_seconds: options.pollSeconds ?? 60 }
  await page.route('**/v1/console/**', async (route) => {
    const request = route.request()
    const url = new URL(request.url())
    const path = url.pathname.replace('/v1/console', '')
    const method = request.method()
    state.calls.push(`${method} ${path}${url.search}`)
    if (request.postData()) state.bodies.set(`${method} ${path}`, request.postDataJSON())
    const send = (json: unknown, status = 200) => route.fulfill({ status, contentType: 'application/json', json })
    const error = state.failures.get(path)
    if (error) return send({ error: 'test_failure', message: 'Test service unavailable' }, error)
    // A stream cannot be fulfilled from here, so the live views run as they
    // do with no stream: polling (CN-075). live.spec.ts serves one in-page.
    if (path === '/events') return send({ error: 'not_found', message: 'no event stream in this fixture' }, 404)
    if (path === '/auth/methods') return send({ local_accounts: true, providers: [{ id: 'work', label: 'Work SSO' }] })
    if (path === '/auth/login') { state.signedIn = true; return send(session) }
    if (path === '/auth/refresh') return send(state.signedIn ? session : { error: 'unauthorized' }, state.signedIn ? 200 : 401)
    if (path === '/auth/logout') { state.signedIn = false; return send({}) }
    if (path === '/auth/oidc/pending') return send({ issuer: identity.issuer, subject: identity.subject, can_create: true })
    if (path === '/me' && method === 'PATCH') return send({ principal: { ...principal, display_name: (request.postDataJSON() as { display_name: string }).display_name.trim() } })
    if (path === '/me') return send({ principal, roles: perms.includes('users:create') ? ['admin'] : ['user'], permissions: perms, poll_interval_seconds: options.pollSeconds ?? 60, has_password: !options.noPassword })
    if (path === '/me/password' && method === 'POST') {
      if ((request.postDataJSON() as { current_password: string }).current_password !== currentPassword) return send({ error: 'forbidden', message: 'the current password is not correct' }, 403)
      return send({ revoked_sessions: 2 })
    }
    if (method === 'PUT' && /^\/admin\/users\/[^/]+\/password$/.test(path)) return send({ revoked_sessions: 1 })
    if (path.startsWith('/me/remote/') || path.startsWith('/admin/remote/') || /^\/admin\/users\/[^/]+\/remote$/.test(path)) {
      const answer = async (json: unknown, status = 200) => { await send(json, status); return true as const }
      if (await remoteRoute(state.remote, method, path, url, (request.postData() ? request.postDataJSON() : {}) as Json, answer)) return
    }
    if (path === '/me/connections' || path === '/admin/connections') return send({ node: 'harbor-tpe-01', connections: options.empty ? [] : connections, total: options.empty ? 0 : connections.length, next_cursor: '', poll_interval_seconds: options.pollSeconds ?? 60 })
    if (method === 'GET' && (path === '/me/devicekeys' || /^\/admin\/users\/[^/]+\/devicekeys$/.test(path))) return send({ device_keys: options.empty ? [] : [deviceKey], next_cursor: '' })
    if (method === 'GET' && /^\/admin\/users\/[^/]+\/apikeys$/.test(path)) return send({ api_keys: options.empty ? [] : [apiKey], next_cursor: '' })
    if (path === '/me/apikeys' && method === 'POST') { state.created = true; return send({ api_key: apiKey, secret: 'pt_test_ONCE_ONLY_secret_4xZ', notice: 'Shown once' }) }
    if (path === '/me/apikeys') {
      if (state.created && state.failKeysAfterCreate) return send({ error: 'test_failure', message: 'Test service unavailable' }, 503)
      return send({ api_keys: options.empty ? [] : [apiKey], next_cursor: '' })
    }
    if (path === '/me/identities') return send({ identities: options.empty ? [] : [identity], next_cursor: '' })
    if (path === '/settings') {
      const scope = url.searchParams.get('scope') as 'user' | 'global'
      if (scope === 'global' && !perms.includes('settings:write') && !perms.includes('remote:manage')) return send({ error: 'forbidden', message: 'the system settings need the settings:write or remote:manage permission' }, 403)
      if (method === 'PUT') state.settings.put(scope, (request.postDataJSON() as { values: Record<string, string | null> }).values)
      return send(state.settings.body(scope, perms))
    }
    if (path === '/admin/permission-grants') {
      const provider = url.searchParams.get('provider') ?? ''
      const key = url.searchParams.get('key') ?? ''
      const held = provider === 'role' ? (state.roleGrants[key] ??= []) : (state.userGrants[key] ??= [])
      if (method === 'PUT') {
        for (const c of (request.postDataJSON() as { permissions: { name: string; granted: boolean }[] }).permissions) {
          if (!perms.includes(c.name)) continue
          const at = held.indexOf(c.name)
          if (c.granted && at < 0) held.push(c.name)
          if (!c.granted && at >= 0) held.splice(at, 1)
        }
      }
      const roleOf = provider === 'user' ? (key === anotherUser.id ? ['user'] : ['admin']) : []
      return send({ provider, key, permissions: permissionDefs.map((d) => {
        const by = [...(held.includes(d.name) ? [{ provider, key }] : []), ...roleOf.filter((r) => state.roleGrants[r]?.includes(d.name)).map((r) => ({ provider: 'role', key: r }))]
        return { ...d, granted: by.length > 0, granted_by: by, editable: perms.includes(d.name) }
      }) })
    }
    if (method === 'GET' && /^\/device\/pending\/[^/]+$/.test(path)) {
      if (options.empty) return send({ error: 'not_found', message: 'no registration is waiting under this link; run qalum login again' }, 404)
      return send({ pending: { ...pendingDevice, handle: decodeURIComponent(path.split('/')[3]) } })
    }
    if (path === '/admin/users/pending') return send({ pending: options.empty ? [] : [{ ...anotherUser, created_at: created, identities: [identity] }], total: options.empty ? 0 : 1, next_cursor: '' })
    if (path === '/admin/users') {
      const role = url.searchParams.get('role')
      const q = (url.searchParams.get('q') ?? '').toLowerCase()
      const users = (options.empty ? [] : [principal, anotherUser])
        .filter((u) => !role || u.roles.includes(role))
        .filter((u) => !q || u.display_name.toLowerCase().includes(q) || u.subject.toLowerCase().includes(q))
      return send({ users, next_cursor: '' })
    }
    if (path === '/admin/permissions') return send({ permissions: permissionDefs, next_cursor: '' })
    if (/^\/admin\/users\/[^/]+$/.test(path)) return send({ principal: anotherUser, devices: 1, revoked_devices: 0, api_keys: 1, revoked_api_keys: 0, live_connections: 1, sessions: 12 })
    // Custom roles (roles:write): kept in state, refused like the server
    // refuses a taken name or a built-in role.
    const customRole = (r: { name: string; description: string }) => ({ ...r, builtin: false, permissions: state.roleGrants[r.name] ?? [], user_count: 0 })
    const roleTaken = (name: string, except = '') => ['admin', 'user', ...state.customRoles.map((r) => r.name)].some((n) => n !== except && n.toLowerCase() === name.toLowerCase())
    if (path === '/admin/roles' && method === 'POST') {
      const body = request.postDataJSON() as { name: string; description?: string }
      const name = body.name.trim()
      if (roleTaken(name)) return send({ error: 'conflict', message: `a role named ${name} already exists` }, 409)
      const role = { name, description: (body.description ?? '').trim() }
      state.customRoles.push(role)
      return send({ role: customRole(role) }, 201)
    }
    if (/^\/admin\/roles\/[^/]+$/.test(path)) {
      const name = decodeURIComponent(path.split('/')[3])
      if (name === 'admin' || name === 'user') return send({ error: 'conflict', message: `the built-in role ${name} cannot be changed or deleted` }, 409)
      const role = state.customRoles.find((r) => r.name === name)
      if (!role) return send({ error: 'not_found', message: `no role named ${name}` }, 404)
      if (method === 'DELETE') {
        state.customRoles = state.customRoles.filter((r) => r !== role)
        delete state.roleGrants[name]
        return send({ deleted: name })
      }
      const body = request.postDataJSON() as { name?: string; description?: string }
      const next = body.name?.trim() ?? role.name
      if (roleTaken(next, role.name)) return send({ error: 'conflict', message: `a role named ${next} already exists` }, 409)
      if (next !== role.name && state.roleGrants[role.name]) { state.roleGrants[next] = state.roleGrants[role.name]; delete state.roleGrants[role.name] }
      role.name = next
      if (body.description !== undefined) role.description = body.description.trim()
      return send({ role: customRole(role) })
    }
    if (path === '/admin/roles') return send({ roles: [{ name: 'admin', description: 'Manage this deployment.', builtin: true, permissions: state.roleGrants.admin, user_count: 1 }, { name: 'user', description: 'Manage your tunnels and credentials.', builtin: true, permissions: state.roleGrants.user, user_count: 1 }, ...state.customRoles.map(customRole)], next_cursor: '' })
    if (path === '/admin/sessions') return send({ sessions: options.empty ? [] : connections.map((conn) => ({ ...conn, id: conn.session_id, allocated_prefix: conn.prefix, requested_prefix: conn.prefix, ended_at: created, end_reason: 'client_closed' })), next_cursor: '' })
    if (path === '/admin/audit/events' && url.searchParams.getAll('type').includes('role_granted')) return send({ events: options.empty ? [] : roleChangeEvents, names: { [principal.id]: principal.display_name, [anotherUser.id]: anotherUser.display_name }, next_cursor: '' })
    if (path === '/admin/audit/events') return send({ events: options.empty ? [] : auditEvents, names: { [principal.id]: principal.display_name, [anotherUser.id]: anotherUser.display_name }, next_cursor: '' })
    if (path === '/admin/audit/export') return route.fulfill({ status: 200, contentType: 'application/x-ndjson', body: auditEvents.map((e) => JSON.stringify(e)).join('\n') + '\n' })
    if (method === 'POST' || method === 'DELETE' || method === 'PATCH') return send({ principal: anotherUser, device_key: deviceKey, roles: ['user'], closed: 'session-0', revoked: 'device-1', rejected: 'person-2' })
    return send({ error: 'unhandled_test_fixture', message: `Unhandled ${method} ${path}` }, 500)
  })
  return state
}

export async function seedAppearance(page: Page, daylight: DaylightChoice = 'day', motion = false, locale = 'en') {
  await page.addInitScript(({ appearanceKey, daylight, motion, locale }) => {
    localStorage.setItem(appearanceKey, JSON.stringify({ version: 1, daylight, motion }))
    localStorage.setItem('qalum.console.locale', locale)
  }, { appearanceKey, daylight, motion, locale })
}

export async function chooseAppearance(page: Page, daylight: DaylightChoice) {
  await page.getByTestId('appearance-trigger').click()
  await chooseDaylight(page, daylight)
  await page.getByTestId('appearance-close').click()
}

/** The dialog must already be open. Fixed choices live in its styled popup. */
export async function chooseDaylight(page: Page, daylight: DaylightChoice) {
  if (daylight === 'auto' || daylight === 'location') {
    await page.locator(`.appearance-daylight input[value="${daylight}"]`).check()
    return
  }
  await page.getByTestId('appearance-fixed-radio').check()
  const trigger = page.getByTestId('appearance-fixed-trigger')
  if (await trigger.getAttribute('aria-expanded') !== 'true') await trigger.click()
  await page.getByTestId(`appearance-period-${daylight}`).click()
}

export async function noPageOverflow(page: Page) {
  const size = await page.evaluate(() => ({ width: document.documentElement.scrollWidth, viewport: window.innerWidth }))
  expect(size.width, `Page overflow at ${page.url()} (${size.width}px / ${size.viewport}px)`).toBeLessThanOrEqual(size.viewport + 1)
}

export async function capture(page: Page, testInfo: TestInfo, name: string) {
  // Source burrow illustrations and fonts must settle before capturing.
  const panorama = page.locator('.habitat')
  const layers = page.locator('.burrow-art__layer')
  if (await panorama.count()) {
    await expect(panorama).toBeVisible()
    await panorama.locator('image').evaluateAll(async nodes => {
      await Promise.all(nodes.map(node => new Promise<void>((resolve,reject) => {
        const image = new Image()
        image.onload = () => resolve()
        image.onerror = () => reject(new Error('Panorama artwork failed to load'))
        image.src = node.getAttribute('href') || ''
      })))
    })
  } else {
  await expect(layers).toHaveCount(2)
  await expect(layers.nth(0)).toBeVisible()
  await expect(layers.nth(1)).toBeVisible()
  await layers.evaluateAll(async (imgs) => {
    await Promise.all((imgs as HTMLImageElement[]).map((img) => img.decode()))
  })
  }
  await page.evaluate(() => document.fonts.ready)
  await expect(page).toHaveScreenshot(`${name}.png`, { fullPage: true, animations: 'disabled', threshold: .08, maxDiffPixels: 120 })
  const path = testInfo.outputPath(`${name}.png`)
  await page.screenshot({ path, fullPage: true, animations: 'disabled' })
  await testInfo.attach(name, { path, contentType: 'image/png' })
}

export async function freezeVisualTime(page: Page) {
  await page.clock.setFixedTime(new Date('2026-09-11T12:00:00+08:00'))
}
