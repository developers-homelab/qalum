// shared.ts is what the pages of 存取管理 say the same way.
import { ref } from 'vue'
import * as api from '../../api'
import type { Principal } from '../../api'
import { t } from '../../i18n'
import { hasPermission } from '../../requestState'

/** groupIcon is the icon a permission group is shown with. */
export function groupIcon(group: string): string {
  return {
    tunnels: 'tunnels', apikeys: 'key', devicekeys: 'device', users: 'users', roles: 'roles',
    identities: 'account', remote: 'remote', audit: 'audit', settings: 'gear',
  }[group] ?? 'folder'
}

/** statusLabel is an account status in words. */
export function statusLabel(status: string): string {
  switch (status) {
    case 'active': return t('statusActive')
    case 'suspended': return t('statusSuspended')
    case 'pending_approval': return t('rolesStatusPending')
    default: return status
  }
}

/** statusTag is the tag class an account status is shown with. Every page
 * of the area uses it: the users page used to call anything not active
 * "suspended", which offered Resume on an account awaiting approval. */
export function statusTag(status: string): string {
  switch (status) {
    case 'active': return 'tag tag--ok'
    case 'suspended': return 'tag tag--warn'
    case 'pending_approval': return 'tag tag--brass'
    default: return 'tag'
  }
}

/** nameOf is how an account is named on screen. */
export const nameOf = (p: Pick<Principal, 'display_name' | 'subject'>): string => p.display_name || p.subject

/** How many accounts await approval, for whoever may approve them; null until
 * read. The menu and the tab show it. */
export const pendingCount = ref<number | null>(null)

/** refreshPendingCount reads the count again. A failure leaves the last one:
 * a number in the menu is not worth an error. */
export async function refreshPendingCount(): Promise<void> {
  if (!hasPermission('users:approve')) {
    pendingCount.value = null
    return
  }
  try {
    pendingCount.value = (await api.pendingUsers({ limit: 1 })).total
  } catch {
    // Keep what was shown.
  }
}
