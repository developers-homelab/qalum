// session.ts is the app-wide view of who is signed in and what they may do.
//
// The principal and its permissions are re-read from the server rather than
// remembered from login, because the server decides what this session may do on
// every request (CN-012/CN-021): a console that rendered admin controls from a
// value captured at login would show them to somebody demoted a minute ago.
//
// What the UI conditions on is a permission, never a role name (AUTH-072). A
// deployment that adds a third role gets the right controls without a frontend
// change, and a control that appears is one the server will actually allow.

import { computed, ref } from 'vue'
import * as api from './api'
import type { Principal } from './api'

export const principal = ref<Principal | null>(null)
export const roles = ref<string[]>([])
export const permissions = ref<string[]>([])
export const ready = ref(false)
/** Whether the account page offers a password form (has_password on /me). */
export const hasPassword = ref(false)
export const pollSeconds = ref(5)
/** The server build, shown at the foot of the navigation. */
export const serverVersion = ref('')

let restoring: Promise<void> | null = null

/**
 * restore tries to turn the refresh cookie into a session, on page load.
 *
 * It is single-flight, and that is load-bearing rather than an optimisation.
 * Two callers reach it on a cold load of a permission-gated page: the shell,
 * from onMounted, and the router's permission guard, which has to know what
 * this session may do before it can decide (G-6). Both used to run the body
 * below, and both used to call `refresh()`.
 *
 * The refresh token rotates on use. So the first call succeeded and opened a
 * session, the second presented the token the first had just spent, got 401,
 * and cleared the session that had just been established -- and the symptom
 * was that reloading or deep-linking /console/users, /connections, /sessions,
 * /pending or /roles signed you out, while the pages with no permission on
 * them stayed signed in. Sharing the one promise means the second caller
 * waits for the first answer instead of racing it for a token that only works
 * once.
 */
export function restore(): Promise<void> {
  if (restoring) return restoring
  restoring = doRestore().finally(() => {
    restoring = null
  })
  return restoring
}

async function doRestore(): Promise<void> {
  ready.value = false
  try {
    if (!api.hasSession()) {
      if (!(await api.refresh())) {
        clearLocal()
        return
      }
    }
    await load()
  } catch {
    clearLocal()
  } finally {
    ready.value = true
  }
}

/** load re-reads who this is and what they hold. */
export async function load(): Promise<void> {
  const body = await api.me()
  principal.value = body.principal
  roles.value = body.roles ?? []
  permissions.value = body.permissions ?? []
  hasPassword.value = body.has_password ?? false
  if (body.poll_interval_seconds) pollSeconds.value = body.poll_interval_seconds
  serverVersion.value = body.server_version ?? ''
}

export async function signIn(username: string, password: string): Promise<void> {
  // The login response carries the principal but not the permissions. The
  // shell renders the moment `principal` is set, and a page decides what to
  // show while it sets up, so the principal is published only by load(),
  // together with its permissions. Setting it from the login response first
  // left the overview without its summaries until the next reload.
  await api.login(username, password)
  pollSeconds.value = api.pollInterval()
  await load()
  ready.value = true
}

export async function signOut(): Promise<void> {
  await api.logout()
  clearLocal()
}

/** onSessionLost clears local state when the server says the session ended. */
export function onSessionLost(): void {
  api.clearSession()
  clearLocal()
}

function clearLocal(): void {
  principal.value = null
  roles.value = []
  permissions.value = []
  hasPassword.value = false
}

/**
 * can reports whether this caller holds a permission.
 *
 * The `.any` rule of AUTH-073 is applied here too: holding the wider form is
 * sufficient for the narrower one, so an administrator does not need both to
 * see their own rows.
 */
export function can(permission: string): boolean {
  if (permissions.value.includes(permission)) return true
  if (permission.endsWith('.any')) return false
  return permissions.value.includes(`${permission}.any`)
}

/** canAny reports whether any of several permissions is held, for a nav item
 * that leads to a screen with more than one thing on it. */
export function canAny(...names: string[]): boolean {
  return names.some((n) => can(n))
}

/** administrative is what the navigation uses to decide whether to offer the
 * admin section at all. It is still a permission question, not a role one. */
export const administrative = computed(() =>
  canAny('users:read', 'tunnels:read.any', 'roles:assign', 'users:approve', 'audit:read', 'remote:manage',
    'settings:write', 'roles.permissions:write', 'users.permissions:write'),
)
