// api.ts is the only place that talks to the server.
//
// The access token lives here, in a module variable, and nowhere else (CN-015).
// It is deliberately not in localStorage or sessionStorage: a token a script
// can read is a token an XSS can exfiltrate, and the refresh cookie that
// outlives it is HttpOnly for the same reason. Reloading the page therefore
// starts with no access token and asks the refresh endpoint for one, which is
// the intended cost.

import { shortSubject } from './format'

const BASE = '/v1/console'

export interface Principal {
  id: string
  issuer: string
  subject: string
  display_name: string
  email?: string
  /** Roles held, by name. This replaced `is_admin`, which the server stopped
   * sending: the flag only ever tracked the promote button, so an account
   * granted the role any other way -- seeded, `admin role grant`, an OIDC
   * claim -- read as false. The frontend kept reading the field anyway, so the
   * admin column was blank for every administrator and the demote branch was
   * unreachable. */
  roles: string[]
  /** Identities that can sign in as this account. Empty for a local account,
   * whose issuer/subject carry it instead. */
  identities?: ExternalIdentity[]
  status: string
}

/** isAdmin is the one place that decides what "administrator" means on screen,
 * so the answer cannot drift between the list, the actions and the role
 * matrix. */
export const isAdmin = (p: Principal): boolean => (p.roles ?? []).includes('admin')

/** DeviceKey is a machine's Ed25519 key (AUTH-002). The server holds only the
 * public half, which is why a fingerprint is the only way to identify one. */
export interface DeviceKey {
  id: string
  kind: string
  hostname?: string
  label?: string
  fingerprint: string
  /** Where the login that made this key came from (AUTH-027). Absent for a
   * key pasted in by hand. */
  registered_from?: string
  registered_from_trusted?: boolean
  created_at: string
  last_used_at?: string
  revoked_at?: string
  revoke_reason?: string
  /** Whether the key holds a live channel on this node right now: which entry
   * is the machine in front of you (CN-062). */
  connected: boolean
}

/** ApiKey is a credential for a machine with nobody at the keyboard
 * (AUTH-004). The secret is shown once, at creation, and never again. */
export interface ApiKey {
  id: string
  kind: string
  label?: string
  created_at: string
  last_used_at?: string
  revoked_at?: string
  revoke_reason?: string
  connected: boolean
}

/** ExternalIdentity is one (issuer, subject) sign-in bound to this account. */
export interface ExternalIdentity {
  id: string
  issuer: string
  /** The display name of the provider with this issuer -- what the login page
   * calls it. Absent when no configured provider has the issuer any more. */
  provider?: string
  subject: string
  email?: string
  created_at: string
}

/** PendingDevice is a public key waiting for its owner to approve it
 * (AUTH-023). The fingerprint is how the person checks it is the key their
 * machine printed. */
export interface PendingDevice {
  handle: string
  /** pending, or awaiting_confirmation when this account approved it and the
   * code has not been typed into the CLI yet (AUTH-026). */
  status: 'pending' | 'awaiting_confirmation'
  hostname?: string
  label?: string
  fingerprint: string
  /** Where `qalum login` ran, and where the person viewing is (AUTH-025).
   * Resolved the same way, so a difference is real; sameness proves nothing,
   * since two requests through an unconfigured proxy both look like it. */
  client_address?: string
  client_address_trusted: boolean
  viewer_address?: string
  /** Approving as this account shows a code instead of finishing the login. */
  confirmation_required: boolean
  created_at: string
  expires_at: string
}

/** ApproveResult is a key, or -- for an account that asks for one -- the
 * confirmation code to type into the CLI. The code is shown once. */
export type ApproveResult =
  | { device_key: DeviceKey; confirmation_code?: undefined }
  | { confirmation_code: string; expires_at: string; device_key?: undefined }

/** PendingUser is a first OIDC sign-in awaiting approval (AUTH-054). */
export interface PendingUser {
  id: string
  display_name: string
  email?: string
  created_at: string
  identities: ExternalIdentity[]
}

export interface Role {
  name: string
  description?: string
  builtin: boolean
  /** The permissions granted to the role (AUTH-070), by code. */
  permissions: string[]
  /** How many accounts hold the role, whatever their status. */
  user_count: number
}

/** PermissionDef is one permission the server defines (AUTH-074): its group
 * and whose resources it reaches. Its words are the console's
 * (permissionText.ts). */
export interface PermissionDef {
  name: string
  group: string
  scope: 'own' | 'any' | 'system' | string
  /** The permission this one sits under, '' for none. */
  parent?: string
  /** The grant providers it may be granted through; empty means all. */
  allowed_providers?: string[]
  enabled?: boolean
}

export interface Connection {
  session_id: string
  principal_id: string
  principal_name?: string
  credential_id: string
  credential_label?: string
  prefix: string
  public_host?: string
  client_address?: string
  client_address_trusted: boolean
  started_at: string
  elapsed_seconds: number
  bytes_in: number
  bytes_out: number
  requests: number
}

export interface SessionRecord {
  id: string
  principal_id: string
  principal_name?: string
  credential_id?: string
  requested_prefix?: string
  allocated_prefix?: string
  started_at: string
  ended_at?: string
  end_reason?: string
  client_address?: string
  client_address_trusted?: boolean
  bytes_in: number
  bytes_out: number
  requests: number
}

/** UserDetail is what an account holds. `devices` counts its device keys and
 * `api_keys` its API keys, revoked ones included and also counted apart. */
export interface UserDetail {
  principal: Principal
  devices: number
  revoked_devices: number
  api_keys: number
  revoked_api_keys: number
  live_connections: number
  sessions: number
}

export interface ConnectionsResponse {
  node: string
  connections: Connection[]
  /** Every live tunnel the listing covers, not just this page (CN-044). */
  total: number
  next_cursor: string
  poll_interval_seconds: number
}

/** Page is where a listing continues (CN-042): a cursor from the previous
 * answer, and how many to read. */
export interface Page {
  cursor?: string
  limit?: number
}

/** paged appends a page's cursor and limit to a path that may already carry
 * a query. */
function paged(path: string, page: Page = {}, params = new URLSearchParams()): string {
  if (page.cursor) params.set('cursor', page.cursor)
  if (page.limit) params.set('limit', String(page.limit))
  const qs = params.toString()
  return qs ? `${path}?${qs}` : path
}

/** NetworkError is a request that never reached the server, or whose answer
 * never arrived. It is deliberately not an ApiError: there is no status and no
 * envelope, and a page that cannot tell this apart from a 404 will render an
 * empty list and present a failure to load as a settled answer. */
export class NetworkError extends Error {
  constructor(readonly cause?: unknown) {
    super('the server could not be reached')
  }
}

/** ApiError carries the server error envelope so the UI can say what happened. */
export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
    readonly body?: Record<string, unknown>,
  ) {
    super(message)
  }
}

let accessToken: string | null = null
let pollSeconds = 5

export function setSession(token: string, poll?: number): void {
  accessToken = token
  if (poll && poll > 0) pollSeconds = poll
}

export function clearSession(): void {
  accessToken = null
}

export function hasSession(): boolean {
  return accessToken !== null
}

export function pollInterval(): number {
  return pollSeconds
}

interface SessionResponse {
  access_token: string
  token_type: string
  expires_in: number
  principal: Principal
  poll_interval_seconds?: number
}

async function parse(res: Response): Promise<any> {
  const text = await res.text()
  if (!text) return {}
  try {
    return JSON.parse(text)
  } catch {
    // CN-073 says the API always answers JSON, so this means something other
    // than the API answered -- a proxy error page, most likely.
    throw new ApiError(res.status, 'unexpected_response', `unexpected response (${res.status})`)
  }
}

async function raw(path: string, init: RequestInit = {}): Promise<Response> {
  const headers = new Headers(init.headers)
  if (accessToken) headers.set('Authorization', `Bearer ${accessToken}`)
  if (init.body !== undefined) headers.set('Content-Type', 'application/json')
  try {
    return await fetch(BASE + path, {
      ...init,
      headers,
      // The refresh cookie is scoped to its own path, so this only ever sends
      // it where it belongs.
      credentials: 'same-origin',
      redirect: 'error',
    })
  } catch (e) {
    // fetch rejects when the request never reached the server. That is not an
    // API error and must not be mistaken for one: a page that treats it the
    // same way renders "you have no devices" beside a message that says
    // nothing, and a failure to load reads as a settled answer.
    throw new NetworkError(e)
  }
}

/**
 * request performs an API call, refreshing once on 401 and retrying.
 *
 * The retry is what makes a five-minute access token invisible to the user:
 * the tab keeps working across expiry without a login prompt, and a session
 * that has really ended still ends up at the login screen.
 */
async function request<T>(path: string, init: RequestInit = {}, allowRefresh = true): Promise<T> {
  let res = await raw(path, init)
  if (res.status === 401 && allowRefresh) {
    if (await refresh()) {
      res = await raw(path, init)
    }
  }
  const body = await parse(res)
  if (!res.ok) {
    throw new ApiError(res.status, String(body.error ?? 'error'), String(body.message ?? res.statusText), body)
  }
  return body as T
}

/**
 * openEvents opens the change stream the live views listen to (CN-075),
 * refreshing the session once on 401 as every other call does. It answers
 * the open response, whose body the caller reads line by line.
 */
export async function openEvents(signal: AbortSignal): Promise<Response> {
  let res = await raw('/events', { signal })
  if (res.status === 401 && (await refresh())) res = await raw('/events', { signal })
  if (!res.ok || !res.body) {
    throw new ApiError(res.status, 'events_unavailable', `the event stream is not available (${res.status})`)
  }
  return res
}

/** refresh rotates the refresh cookie into a new access token (CN-013). */
export async function refresh(): Promise<boolean> {
  const res = await fetch(`${BASE}/auth/refresh`, {
    method: 'POST',
    credentials: 'same-origin',
    redirect: 'error',
  })
  if (!res.ok) {
    accessToken = null
    return false
  }
  const body = (await parse(res)) as SessionResponse
  setSession(body.access_token, body.poll_interval_seconds)
  return true
}

export async function login(username: string, password: string): Promise<Principal> {
  const res = await fetch(`${BASE}/auth/login`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ username, password }),
    credentials: 'same-origin',
    redirect: 'error',
  })
  const body = await parse(res)
  if (!res.ok) {
    throw new ApiError(res.status, String(body.error ?? 'error'), String(body.message ?? res.statusText), body)
  }
  const session = body as SessionResponse
  setSession(session.access_token, session.poll_interval_seconds)
  return session.principal
}

export async function logout(): Promise<void> {
  try {
    await raw('/auth/logout', { method: 'POST' })
  } finally {
    clearSession()
  }
}

export interface Me {
  principal: Principal
  /** roles are for display. Nothing conditions on them (AUTH-072). */
  roles?: string[]
  /** permissions is what the UI renders from: the frontend shows a control
   * when the caller holds the permission behind it, not when their role has a
   * name it recognises. */
  permissions?: string[]
  poll_interval_seconds?: number
  /** Whether this account has a password the account page can change: a
   * local account, on a deployment with local accounts. */
  has_password?: boolean
  /** The server build answering, e.g. v0.3.0. */
  server_version?: string
}

export async function me(): Promise<Me> {
  const body = await request<Me>('/me')
  if (body.poll_interval_seconds) pollSeconds = body.poll_interval_seconds
  return body
}

// --- own account ---

/** patchMe changes the caller's own display name. Nothing else about the
 * account can be changed through it. */
export const patchMe = (body: { display_name: string }) =>
  request<{ principal: Principal }>('/me', { method: 'PATCH', body: JSON.stringify(body) })

/** changeMyPassword needs the current password. A wrong one is 403, not 401:
 * the session is fine, and a 401 would refresh and sign out. */
export const changeMyPassword = (current: string, next: string) =>
  request<{ revoked_sessions: number }>('/me/password', {
    method: 'POST',
    body: JSON.stringify({ current_password: current, new_password: next }),
  })

// --- user console ---

export const myConnections = (page: Page = {}) => request<ConnectionsResponse>(paged('/me/connections', page))

export const closeMyConnection = (sessionID: string) =>
  request<{ closed: string; reason: string }>(`/me/connections/${encodeURIComponent(sessionID)}/close`, {
    method: 'POST',
  })

// --- admin console ---

export interface UserQuery {
  status?: string
  /** Only the holders of this role. */
  role?: string
  /** A display name or account containing this, ignoring case. */
  q?: string
  cursor?: string
  limit?: number
}

export function listUsers(q: UserQuery = {}) {
  const params = new URLSearchParams()
  if (q.status) params.set('status', q.status)
  if (q.role) params.set('role', q.role)
  if (q.q) params.set('q', q.q)
  if (q.cursor) params.set('cursor', q.cursor)
  if (q.limit) params.set('limit', String(q.limit))
  const qs = params.toString()
  return request<{ users: Principal[]; next_cursor: string }>(`/admin/users${qs ? `?${qs}` : ''}`)
}

export const showUser = (id: string) => request<UserDetail>(`/admin/users/${encodeURIComponent(id)}`)

export const userDeviceKeys = (id: string, page: Page = {}) =>
  request<{ device_keys: DeviceKey[]; next_cursor: string }>(paged(`/admin/users/${encodeURIComponent(id)}/devicekeys`, page))

export const userApiKeys = (id: string, page: Page = {}) =>
  request<{ api_keys: ApiKey[]; next_cursor: string }>(paged(`/admin/users/${encodeURIComponent(id)}/apikeys`, page))

export const createUser = (body: {
  username: string
  password: string
  display_name?: string
  is_admin?: boolean
}) => request<{ principal: Principal }>('/admin/users', { method: 'POST', body: JSON.stringify(body) })

/** signInSource names where a sign-in came from: the provider as the login page
 * shows it, or the issuer when that provider no longer exists. The issuer is a
 * URL nobody chose to recognise, so it is only the fallback. */
export const signInSource = (i: ExternalIdentity): string => i.provider || i.issuer

/** signInLabel is how one sign-in reads in a sentence or a row: its shortened
 * subject and where it came from. */
export const signInLabel = (i: ExternalIdentity): string => `${shortSubject(i.subject)} · ${signInSource(i)}`

/** identityOf renders who an account is. A local account carries it in
 * issuer/subject; an externally-authenticated one carries it in `identities`,
 * because AUTH-041 moved those columns out of the principal row. Reading only
 * the principal left every OIDC account displayed as a bare separator.
 *
 * An external subject is shortened: providers commonly issue a 64-character
 * hash, which pushed the rest of the row out of view. identityTitleOf gives the
 * full values for the element's title. */
export function identityOf(p: Principal): string {
  const ext = p.identities ?? []
  if (ext.length > 0) return ext.map(signInLabel).join(', ')
  if (p.subject || p.issuer) return `${p.subject} · ${p.issuer}`
  return ''
}

/** identityTitleOf is identityOf unabridged: every subject in full, with its
 * issuer, for a title that holds what the visible line shortens. */
export function identityTitleOf(p: Principal): string {
  const ext = p.identities ?? []
  if (ext.length > 0) return ext.map((i) => `${i.subject} · ${i.issuer}`).join(', ')
  return identityOf(p)
}

export const patchUser = (id: string, body: { display_name?: string; is_admin?: boolean }) =>
  request<{ principal: Principal }>(`/admin/users/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    body: JSON.stringify(body),
  })

/** setUserPassword sets a local account's password without the current one
 * (users:write) and signs that account out of every console session. */
export const setUserPassword = (id: string, next: string) =>
  request<{ revoked_sessions: number }>(`/admin/users/${encodeURIComponent(id)}/password`, {
    method: 'PUT',
    body: JSON.stringify({ new_password: next }),
  })

export const suspendUser = (id: string) =>
  request<{ principal: Principal; closed_tunnels: number }>(
    `/admin/users/${encodeURIComponent(id)}/suspend`,
    { method: 'POST' },
  )

export const resumeUser = (id: string) =>
  request<{ principal: Principal }>(`/admin/users/${encodeURIComponent(id)}/resume`, { method: 'POST' })

/** deleteUser removes a user; its tunnels go with it (AUTH-061). There is no
 * cascade parameter any more: the refusal it guarded turned one decision into
 * two steps, and its branch was where the half-deleted state came from. */
export const deleteUser = (id: string) =>
  request<{ deleted: string; closed_tunnels: number }>(
    `/admin/users/${encodeURIComponent(id)}`,
    { method: 'DELETE' },
  )

export const revokeUserDeviceKey = (id: string, keyID: string) =>
  request<{ revoked: string }>(
    `/admin/users/${encodeURIComponent(id)}/devicekeys/${encodeURIComponent(keyID)}`,
    { method: 'DELETE' },
  )

export const revokeUserApiKey = (id: string, keyID: string) =>
  request<{ revoked: string }>(
    `/admin/users/${encodeURIComponent(id)}/apikeys/${encodeURIComponent(keyID)}`,
    { method: 'DELETE' },
  )

export const adminConnections = (page: Page = {}) => request<ConnectionsResponse>(paged('/admin/connections', page))

export const closeConnection = (sessionID: string) =>
  request<{ closed: string; reason: string }>(
    `/admin/connections/${encodeURIComponent(sessionID)}/close`,
    { method: 'POST' },
  )

export interface SessionQuery {
  principal?: string
  since?: string
  until?: string
  open?: boolean
  cursor?: string
  limit?: number
}

export function listSessions(q: SessionQuery = {}) {
  const params = new URLSearchParams()
  if (q.principal) params.set('principal', q.principal)
  if (q.since) params.set('since', q.since)
  if (q.until) params.set('until', q.until)
  if (q.open !== undefined) params.set('open', String(q.open))
  if (q.cursor) params.set('cursor', q.cursor)
  if (q.limit) params.set('limit', String(q.limit))
  const qs = params.toString()
  return request<{ sessions: SessionRecord[]; next_cursor: string }>(`/admin/sessions${qs ? `?${qs}` : ''}`)
}

// --- login methods (CN-018) ---

export interface AuthMethods {
  local_accounts: boolean
  providers: Array<{ id: string; label: string }>
}

/**
 * methods asks what this deployment offers. The page does not assume: a
 * deployment with no IdP shows only the password form, and one with
 * localAccounts off shows only the providers.
 */
export async function methods(): Promise<AuthMethods> {
  const res = await fetch(`${BASE}/auth/methods`, { credentials: 'same-origin', redirect: 'error' })
  if (!res.ok) return { local_accounts: true, providers: [] }
  return (await parse(res)) as AuthMethods
}

/** oidcStartURL is where the browser goes to begin an IdP login. It is a
 * navigation, not a fetch: the whole point is that the user visits the
 * provider. `returnTo` is the console route to come back to (AUTH-028) -- a
 * device approval, most of all, whose handle would otherwise be lost on the
 * way through the IdP. The server keeps it only if it is a plain console
 * route. */
export function oidcStartURL(providerID: string, returnTo?: string): string {
  const url = `${BASE}/auth/oidc/start?provider=${encodeURIComponent(providerID)}`
  return returnTo && returnTo !== '/' ? `${url}&return=${encodeURIComponent(returnTo)}` : url
}

// --- the 2026-09-06 authentication surface ---

/** myDeviceKeys lists this machine's and every other machine's keys for this
 * account (AUTH-003: one per machine, revoked one at a time). */
export const myDeviceKeys = (page: Page = {}) =>
  request<{ device_keys: DeviceKey[]; next_cursor: string }>(paged('/me/devicekeys', page))

export const revokeMyDeviceKey = (keyID: string) =>
  request<{ revoked: string }>(`/me/devicekeys/${encodeURIComponent(keyID)}`, { method: 'DELETE' })

export const myApiKeys = (page: Page = {}) =>
  request<{ api_keys: ApiKey[]; next_cursor: string }>(paged('/me/apikeys', page))

/** createApiKey returns the secret exactly once (AUTH-005). */
export const createApiKey = (label: string) =>
  request<{ api_key: ApiKey; secret: string; notice: string }>('/me/apikeys', {
    method: 'POST',
    body: JSON.stringify({ label }),
  })

export const revokeMyApiKey = (keyID: string) =>
  request<{ revoked: string }>(`/me/apikeys/${encodeURIComponent(keyID)}`, { method: 'DELETE' })

export const myIdentities = (page: Page = {}) =>
  request<{ identities: ExternalIdentity[]; next_cursor: string }>(paged('/me/identities', page))

export const unbindIdentity = (id: string) =>
  request<{ unbound: string }>(`/me/identities/${encodeURIComponent(id)}`, { method: 'DELETE' })

// --- device-key approval (AUTH-023) ---

/** pendingDevice reads the one registration a login URL names. There is no
 * list: the handle is what ties a pending key to the person at its machine. */
export const pendingDevice = (handle: string) =>
  request<{ pending: PendingDevice }>(`/device/pending/${encodeURIComponent(handle)}`)

export const approveDevice = (handle: string) =>
  request<ApproveResult>(`/device/pending/${encodeURIComponent(handle)}/approve`, {
    method: 'POST',
  })

export const rejectDevice = (handle: string) =>
  request<{ rejected: string }>(`/device/pending/${encodeURIComponent(handle)}/reject`, {
    method: 'POST',
  })

/** registerDeviceManually is AUTH-014: a public key pasted in for a machine
 * that can neither open a browser nor copy a URL out of one. */
export const registerDeviceManually = (body: { public_key: string; hostname?: string; label?: string }) =>
  request<{ device_key: DeviceKey }>('/device/manual', { method: 'POST', body: JSON.stringify(body) })

// --- the account approval queue (AUTH-054) ---

/** pendingUsers pages the queue oldest first; total is its whole length. */
export const pendingUsers = (page: Page = {}) =>
  request<{ pending: PendingUser[]; total: number; next_cursor: string }>(paged('/admin/users/pending', page))

export const approveUser = (id: string) =>
  request<{ principal: Principal }>(`/admin/users/${encodeURIComponent(id)}/approve`, { method: 'POST' })

export const rejectUser = (id: string) =>
  request<{ rejected: string }>(`/admin/users/${encodeURIComponent(id)}/reject`, { method: 'POST' })

// --- roles (AUTH-070) ---

export const listRoles = (page: Page = {}) =>
  request<{ roles: Role[]; next_cursor: string }>(paged('/admin/roles', page))

/** createRole, updateRole and deleteRole manage custom roles (roles:write). A
 * built-in role cannot be changed or deleted. */
export const createRole = (body: { name: string; description?: string }) =>
  request<{ role: Role }>('/admin/roles', { method: 'POST', body: JSON.stringify(body) })

export const updateRole = (name: string, body: { name?: string; description?: string }) =>
  request<{ role: Role }>(`/admin/roles/${encodeURIComponent(name)}`, { method: 'PATCH', body: JSON.stringify(body) })

export const deleteRole = (name: string) =>
  request<{ deleted: string }>(`/admin/roles/${encodeURIComponent(name)}`, { method: 'DELETE' })

export const listPermissions = (page: Page = {}) =>
  request<{ permissions: PermissionDef[]; next_cursor: string }>(paged('/admin/permissions', page))

export const grantRole = (id: string, role: string) =>
  request<{ principal: Principal; roles: string[] }>(`/admin/users/${encodeURIComponent(id)}/roles`, {
    method: 'POST',
    body: JSON.stringify({ role }),
  })

export const revokeRole = (id: string, role: string) =>
  request<{ principal: Principal; roles: string[] }>(
    `/admin/users/${encodeURIComponent(id)}/roles/${encodeURIComponent(role)}`,
    { method: 'DELETE' },
  )

// --- linking an OIDC sign-in to an account (AUTH-050, AUTH-051) ---
//
// Both endpoints are reached without a session: what authorises them is the
// pending sign-in in the link cookie the callback set, and bind additionally
// needs the account password.

export interface PendingSignIn {
  issuer: string
  /** The name the login page shows for the provider the sign-in came through.
   * Absent when that provider was removed since. */
  provider?: string
  subject: string
  email?: string
  display_name?: string
  can_create: boolean
  local_accounts?: boolean
}

// pendingSignIn describes the sign-in waiting to be linked. It reads the
// server's cookie, so the identity never travels in the URL and never lands in
// an access log. A 404 means nothing is pending -- somebody typed the address.
export const pendingSignIn = () => request<PendingSignIn>('/auth/oidc/pending')

export async function createAccountFromSignIn(): Promise<{ status: string; message?: string; return_to?: string }> {
  const res = await fetch(`${BASE}/auth/oidc/create`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: '{}',
    credentials: 'same-origin',
    redirect: 'error',
  })
  const body = await parse(res)
  if (!res.ok) {
    throw new ApiError(res.status, String(body.error ?? 'error'), String(body.message ?? res.statusText), body)
  }
  // 202 means the account was made and is waiting for an administrator
  // (AUTH-054). That is not a failure and there is no session to set.
  if (res.status === 200 && body.principal) {
    if (!(await refresh())) throw new ApiError(401, 'unauthorized', 'session refresh failed')
  }
  return body
}

/** bindSignInToAccount returns the console route the sign-in started from,
 * when there is one (AUTH-028). */
export async function bindSignInToAccount(username: string, password: string): Promise<{ return_to?: string }> {
  const res = await fetch(`${BASE}/auth/oidc/bind`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ username, password }),
    credentials: 'same-origin',
    redirect: 'error',
  })
  const body = await parse(res)
  if (!res.ok) {
    throw new ApiError(res.status, String(body.error ?? 'error'), String(body.message ?? res.statusText), body)
  }
  if (!(await refresh())) throw new ApiError(401, 'unauthorized', 'session refresh failed')
  return { return_to: typeof body.return_to === 'string' ? body.return_to : undefined }
}

// --- OIDC provider settings ---

/** OidcRegistration is what a sign-in that matches no user becomes: an account
 * at once (`auto`), one waiting for an administrator (`approval`), or nothing
 * (`disabled`). Empty defers to the server's identity.registration. */
export type OidcRegistration = '' | 'auto' | 'approval' | 'disabled'

/** OidcProvider is one provider as the settings page shows it. `source`
 * decides what can be done with it: a provider from the server configuration
 * is read-only (`editable` is false), one created in the console is stored in
 * the database. The client secret is never sent, only whether one is set. */
export interface OidcProvider {
  id: string
  display_name: string
  issuer: string
  client_id: string
  has_secret: boolean
  source: 'config' | 'ui'
  editable: boolean
  enabled: boolean
  /** Extra scopes asked for; openid is always sent. */
  scopes: string[]
  /** PEM bundle trusted for this provider's TLS. */
  ca_pem?: string
  /** True when certificate checking is off for this provider. */
  insecure_skip_verify: boolean
  /** The ID-token claim that lists groups; empty means "groups". */
  groups_claim: string
  /** Only members may sign in; empty allows everyone. */
  allowed_groups: string[]
  /** Members get the admin role. */
  admin_groups: string[]
  /** What a new sign-in through it becomes; empty uses the server default
   * (`default_registration` of the list). */
  registration: OidcRegistration
  /** Whether the login page offers it right now. */
  active: boolean
  inactive_reason?: 'disabled' | 'shadowed_by_config'
  created_at?: string
  updated_at?: string
}

export interface OidcProviderInput {
  id?: string
  display_name: string
  issuer?: string
  client_id: string
  /** Empty on update keeps the stored secret. */
  client_secret?: string
  enabled: boolean
  /** Space- or comma-separated. */
  scopes: string
  ca_pem: string
  insecure_skip_verify: boolean
  groups_claim: string
  allowed_groups: string[]
  admin_groups: string[]
  registration: OidcRegistration
}

export const listOidcProviders = (page: Page = {}) =>
  request<{
    providers: OidcProvider[]
    local_accounts: boolean
    redirect_url: string
    /** What a provider with no registration of its own does. */
    default_registration: Exclude<OidcRegistration, ''>
    next_cursor: string
  }>(paged('/admin/oidc/providers', page))

export const createOidcProvider = (input: OidcProviderInput) =>
  request<{ provider: OidcProvider }>('/admin/oidc/providers', { method: 'POST', body: JSON.stringify(input) })

export const updateOidcProvider = (id: string, input: OidcProviderInput) =>
  request<{ provider: OidcProvider }>(`/admin/oidc/providers/${encodeURIComponent(id)}`, {
    method: 'PUT',
    body: JSON.stringify(input),
  })

export const deleteOidcProvider = (id: string) =>
  request<{ deleted: string }>(`/admin/oidc/providers/${encodeURIComponent(id)}`, { method: 'DELETE' })

// --- Remote (RM-060, DESIGN.qalum-remote Appendix A) ---
//
// The owner opens and closes the connections their own paired devices allow,
// and an administrator decides who may. Every shape below is Appendix A's.

/** A system-wide answer, and what an account's own setting resolves to. */
export type RemoteDecision = 'allow' | 'deny'
/** An account's own setting: follow the system default, or override it (RM-001). */
export type RemoteAccess = 'follow' | RemoteDecision

/** The device key a pairing was started with (RM-011). */
export interface RemoteDeviceKey {
  id: string
  label?: string
  hostname?: string
  fingerprint: string
  /** Where the login that made the key came from. Only the pairing screen
   * reads it. */
  registered_from?: string
}

/** RemotePairing is one pairing as its confirmation screen reads it. */
export interface RemotePairing {
  device_id: string
  hostname: string
  status: 'pending' | 'active' | 'revoked' | 'expired'
  pairing_version: number
  created_at: string
  expires_at: string
  device_key: RemoteDeviceKey
  /** The account has a local password, and confirming asks for it. */
  needs_password: boolean
  /** Without a local password: whether this session is recent enough to
   * confirm with (RM-011). */
  reauth_ok: boolean
}

/** RemoteConnection is one entry of a device's snapshot (RM-031). Every value
 * comes from the device, through the server. */
export interface RemoteConnection {
  id: string
  name: string
  scope: 'global' | 'local'
  /** The local config root's directory name; empty for the user config's. */
  dir?: string
  /** The configuration hash an open is bound to. */
  version: string
  target: string
  prefix?: string
  state: 'closed' | 'starting' | 'running'
  /** Who started it, while it runs. */
  origin?: 'local' | 'remote' | ''
  /** The running tunnel a close is bound to. */
  instance_id?: string
  public_url?: string
  /** Where an open is expected to publish it; empty when the name is only
   * assigned at open time. */
  expected_url?: string
  /** A connection of the user config as it is saved, for the edit form
   * (RM-082); absent for a local config's, which no console changes. */
  settings?: RemoteSettings
}

/** RemoteSettings is a connection of the user config as the console writes it
 * (RM-082): the daemon API's ConnectionRequest fields. Empty strings and zeros
 * take the defaults `qalum config connection add` gives. */
export interface RemoteSettings {
  name: string
  app: string
  service_host: string
  service_port: number
  service_protocol: string
  service_sni: string
  service_tls_verify: boolean
  detach: boolean
  inspect: boolean
  inspect_max_entries: number
  inspect_max_mb: number
  restart: string
}

/** RemoteDevice is one of the caller's paired devices. connections is only
 * there while the device is online and synced. */
export interface RemoteDevice {
  id: string
  hostname: string
  status: 'active' | 'revoked'
  online: boolean
  synced: boolean
  /** The server node the device's Remote connection is held on. */
  node?: string
  last_seen_at?: string
  created_at: string
  device_key: RemoteDeviceKey
  connections?: RemoteConnection[]
  /** The device lets this server add, change and remove its connections of
   * the user config (`qalum remote manage on`, RM-080). Only known while
   * it is online and synced. */
  manage_connections?: boolean
}

/** RemoteOp is one console operation and where it stands (RM-043). */
export interface RemoteOp {
  op_id: string
  device_id: string
  connection_id: string
  /** The connection a create, update or delete is for. */
  connection_name?: string
  action: 'open' | 'close' | 'create' | 'update' | 'delete'
  /** pending: no answer yet; unknown: the device went away before it
   * answered, so the result is waiting to be confirmed. */
  state: 'pending' | 'done' | 'failed' | 'unknown'
  code?: string
  message?: string
  public_url?: string
  instance_id?: string
  created_at: string
  finished_at?: string
}

/** RemoteUser is one account as the Remote access page lists it. */
export interface RemoteUser {
  principal: Principal
  access: RemoteAccess
  effective: RemoteDecision
  /** Whether effective came from the system default or the account's own
   * setting. */
  source: 'default' | 'account'
}

/** AdminRemoteDevice is a pairing as an administrator lists it. */
export interface AdminRemoteDevice {
  id: string
  principal_id: string
  principal_name?: string
  hostname: string
  status: string
  online: boolean
  last_seen_at?: string
  created_at: string
}

const remoteDevicePath = (id: string) => `/me/remote/devices/${encodeURIComponent(id)}`

export const remotePairing = (id: string) =>
  request<{ pairing: RemotePairing }>(`/me/remote/pairings/${encodeURIComponent(id)}`)

/** confirmRemotePairing finishes a pairing (RM-011). The password goes only
 * when the pairing asks for one. */
export const confirmRemotePairing = (id: string, body: { code: string; password?: string }) =>
  request<{ pairing: RemotePairing }>(`/me/remote/pairings/${encodeURIComponent(id)}/confirm`, {
    method: 'POST',
    body: JSON.stringify(body),
  })

export interface RemoteDevicesResponse {
  devices: RemoteDevice[]
  allowed?: boolean
}

export const myRemoteDevices = () => request<RemoteDevicesResponse>('/me/remote/devices')

export const revokeRemoteDevice = (id: string) =>
  request<{ revoked: string }>(remoteDevicePath(id), { method: 'DELETE' })

/** openRemoteConnection and closeRemoteConnection answer the operation: done,
 * failed or unknown (200), or pending (202) when the device has not answered
 * in time. The op_id is the caller's; sending the same one again is the same
 * operation (RM-043). */
export const openRemoteConnection = (deviceID: string, connectionID: string, body: { op_id: string; config_version: string }) =>
  request<{ op: RemoteOp }>(`${remoteDevicePath(deviceID)}/connections/${encodeURIComponent(connectionID)}/open`, {
    method: 'POST',
    body: JSON.stringify(body),
  })

export const closeRemoteConnection = (deviceID: string, connectionID: string, body: { op_id: string; instance_id: string }) =>
  request<{ op: RemoteOp }>(`${remoteDevicePath(deviceID)}/connections/${encodeURIComponent(connectionID)}/close`, {
    method: 'POST',
    body: JSON.stringify(body),
  })

/** createRemoteConnection, updateRemoteConnection and deleteRemoteConnection
 * change a connection of the device's user config (RM-080..RM-082), and
 * answer as an open does. Update and delete are bound to the version the page
 * showed. */
export const createRemoteConnection = (deviceID: string, body: { op_id: string; settings: RemoteSettings }) =>
  request<{ op: RemoteOp }>(`${remoteDevicePath(deviceID)}/connections`, {
    method: 'POST',
    body: JSON.stringify(body),
  })

export const updateRemoteConnection = (deviceID: string, connectionID: string, body: { op_id: string; config_version: string; settings: RemoteSettings }) =>
  request<{ op: RemoteOp }>(`${remoteDevicePath(deviceID)}/connections/${encodeURIComponent(connectionID)}`, {
    method: 'PUT',
    body: JSON.stringify(body),
  })

export const deleteRemoteConnection = (deviceID: string, connectionID: string, body: { op_id: string; config_version: string }) =>
  request<{ op: RemoteOp }>(`${remoteDevicePath(deviceID)}/connections/${encodeURIComponent(connectionID)}`, {
    method: 'DELETE',
    body: JSON.stringify(body),
  })

export const remoteOp = (deviceID: string, opID: string) =>
  request<{ op: RemoteOp }>(`${remoteDevicePath(deviceID)}/ops/${encodeURIComponent(opID)}`)

export const remotePolicy = () => request<{ default: RemoteDecision }>('/admin/remote/policy')

/** setRemotePolicy answers how many pairings the change revoked (RM-002). */
export const setRemotePolicy = (value: RemoteDecision) =>
  request<{ default: RemoteDecision; revoked_pairings: number }>('/admin/remote/policy', {
    method: 'PUT',
    body: JSON.stringify({ default: value }),
  })

export const remoteUsers = (page: Page = {}) =>
  request<{ default: RemoteDecision; users: RemoteUser[]; next_cursor: string }>(paged('/admin/remote/users', page))

export const setUserRemoteAccess = (id: string, access: RemoteAccess) =>
  request<{ principal_id: string; access: RemoteAccess; effective: RemoteDecision; revoked_pairings: number }>(
    `/admin/users/${encodeURIComponent(id)}/remote`,
    { method: 'PUT', body: JSON.stringify({ access }) },
  )

/** adminRemoteDevices lists every pairing; seenBefore (RFC 3339) keeps those
 * last seen before it, for clearing out old ones. */
export function adminRemoteDevices(seenBefore: string | undefined, page: Page = {}) {
  const params = new URLSearchParams()
  if (seenBefore) params.set('seen_before', seenBefore)
  return request<{ devices: AdminRemoteDevice[]; next_cursor: string }>(paged('/admin/remote/devices', page, params))
}

export const deleteRemoteDevice = (id: string) =>
  request<{ deleted: string }>(`/admin/remote/devices/${encodeURIComponent(id)}`, { method: 'DELETE' })

// --- the audit trail (CN-084, CN-085) ---

/** AuditEvent is one record as the audit page reads it. detail is the stored
 * object; actor_id in it names who acted, when somebody did. */
export interface AuditEvent {
  seq: number
  id: string
  occurred_at: string
  event_type: string
  principal_id?: string
  credential_id?: string
  detail: unknown
}

/** AuditQuery is the export's filter: RFC3339 bounds, one principal, and an
 * event type -- or several, any of which matches. */
export interface AuditQuery {
  since?: string
  until?: string
  principal?: string
  type?: string | string[]
}

function auditParams(q: AuditQuery): URLSearchParams {
  const params = new URLSearchParams()
  if (q.since) params.set('since', q.since)
  if (q.until) params.set('until', q.until)
  if (q.principal) params.set('principal', q.principal)
  for (const type of Array.isArray(q.type) ? q.type : q.type ? [q.type] : []) params.append('type', type)
  return params
}

/** listAuditEvents reads one page of the trail, newest first, with the names
 * of the accounts the page mentions. */
export const listAuditEvents = (q: AuditQuery, page: Page = {}) =>
  request<{ events: AuditEvent[]; names: Record<string, string>; next_cursor: string }>(
    paged('/admin/audit/events', page, auditParams(q)),
  )

/** exportAudit reads the whole filtered export (AUD-014) a page at a time,
 * following the cursor the server puts in a header, and returns it as one
 * JSON Lines text. It goes through raw() because the body is JSON Lines,
 * which request() would refuse to parse, and an <a href> download would not
 * carry the access token. */
export async function exportAudit(q: AuditQuery): Promise<string> {
  const parts: string[] = []
  let cursor = ''
  const seen = new Set<string>()
  for (;;) {
    const path = paged('/admin/audit/export', { cursor }, auditParams(q))
    let res = await raw(path)
    if (res.status === 401 && (await refresh())) res = await raw(path)
    if (!res.ok) {
      const body = await parse(res)
      throw new ApiError(res.status, String(body.error ?? 'error'), String(body.message ?? res.statusText), body)
    }
    parts.push(await res.text())
    const next = res.headers.get('X-Qalum-Next-Cursor') ?? ''
    if (!next) return parts.join('')
    // A cursor handed back twice would loop for ever: a server fault, said.
    if (seen.has(next)) throw new ApiError(500, 'repeated_cursor', 'the server returned the same page twice')
    seen.add(next)
    cursor = next
  }
}

// --- permission grants (AUTH-070, after ABP's permission management) ---

/** The grant providers: a role, or one account directly. */
export type GrantProvider = 'role' | 'user'

export interface GrantedBy {
  provider: GrantProvider | string
  key: string
}

/** One permission as seen from one role or account. */
export interface GrantInfo extends PermissionDef {
  granted: boolean
  granted_by: GrantedBy[]
  /** False for a permission the caller does not hold: nobody hands out what
   * they do not have. */
  editable: boolean
}

export interface GrantsBody {
  provider: GrantProvider
  key: string
  permissions: GrantInfo[]
}

const grantsPath = (provider: GrantProvider, key: string) =>
  `/admin/permission-grants?provider=${encodeURIComponent(provider)}&key=${encodeURIComponent(key)}`

export const getGrants = (provider: GrantProvider, key: string) => request<GrantsBody>(grantsPath(provider, key))

/** setGrants changes the listed permissions only. */
export const setGrants = (provider: GrantProvider, key: string, changes: { name: string; granted: boolean }[]) =>
  request<GrantsBody>(grantsPath(provider, key), { method: 'PUT', body: JSON.stringify({ permissions: changes }) })

// --- settings (DESIGN.qalum-settings.md) ---

/** The value providers, most specific first. */
export type SettingProvider = 'user' | 'global' | 'config' | 'default'
/** The two pages a person sees: their own values, and the server's. */
export type SettingScope = 'user' | 'global'

export interface SettingLayer {
  provider: SettingProvider
  value: string
  has: boolean
  /** Where a configuration value came from: file, environment or command line. */
  source?: string
}

export interface SettingView {
  name: string
  group: string
  kind: 'string' | 'bool' | 'int' | 'duration' | 'size' | 'enum' | 'list' | 'lines' | 'map'
  enum?: string[]
  apply: string
  providers: SettingProvider[]
  value: string
  has_value: boolean
  provider: SettingProvider | ''
  secret: boolean
  locked: boolean
  writable: boolean
  managed_by?: string
  chain: SettingLayer[]
}

export interface SettingItem {
  index: number
  provider: SettingProvider
  fields: Record<string, string>
  secret_set?: string[]
  writable: boolean
}

export interface SettingList {
  name: string
  group: string
  fields: SettingView[]
  items: SettingItem[]
  writable: boolean
  managed_by?: string
}

export interface SettingsBody {
  scope: SettingScope
  settings: SettingView[]
  lists: SettingList[]
  next_index: Record<string, number>
}

export const getSettings = (scope: SettingScope) => request<SettingsBody>(`/settings?scope=${scope}`)

/** setSettings writes a batch; null clears the scope's value so the setting
 * inherits again. Either all of it is stored or none. */
export const setSettings = (scope: SettingScope, values: Record<string, string | null>) =>
  request<SettingsBody>(`/settings?scope=${scope}`, { method: 'PUT', body: JSON.stringify({ values }) })
