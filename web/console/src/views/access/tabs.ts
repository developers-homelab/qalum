// tabs.ts is the one list of 存取管理's tabs: the router guards each by its
// permission, the menu shows the area to whoever may open one of them, and the
// page draws them. Each permission is the one the server checks for what the
// tab reads (DESIGN.qalum-console.md §5).
import type { Messages } from '../../i18n'
import { hasPermission } from '../../requestState'

export interface AccessTab {
  id: 'users' | 'pending' | 'roles' | 'permissions' | 'changes'
  route: string
  label: keyof Messages
  permission: string
}

export const ACCESS_TABS: AccessTab[] = [
  { id: 'users', route: 'access-users', label: 'navUsers', permission: 'users:read' },
  { id: 'pending', route: 'access-pending', label: 'navPending', permission: 'users:approve' },
  { id: 'roles', route: 'access-roles', label: 'rolesTabOverview', permission: 'roles:assign' },
  { id: 'permissions', route: 'access-permissions', label: 'rolesTabPermissions', permission: 'roles:assign' },
  // The trail is the audit log's, read with audit:read. It is a tab here for
  // whoever manages accounts; audit:read alone has the audit page.
  { id: 'changes', route: 'access-changes', label: 'rolesTabChanges', permission: 'audit:read' },
]

/** The permissions any one of which opens the area. */
export const ACCESS_ENTRY = ['users:read', 'users:approve', 'roles:assign']

/** accessTabs is the tabs the caller may open, in order. */
export function accessTabs(): AccessTab[] {
  if (!ACCESS_ENTRY.some(hasPermission)) return []
  return ACCESS_TABS.filter((tab) => hasPermission(tab.permission))
}
