// grants.ts is the console's side of ABP's permission management dialog: a
// change to one permission takes its family along. Granting a permission
// grants its parent too, and revoking one revokes the permissions under it,
// so a role or an account never holds a child without the permission it
// belongs to. The server stores what it is sent.
import type { PermissionDef } from './api'

export interface GrantChange {
  name: string
  granted: boolean
}

/** familyChanges is the batch that grants (or revokes) one permission. */
export function familyChanges(
  permissions: PermissionDef[],
  holds: (name: string) => boolean,
  name: string,
  grant: boolean,
): GrantChange[] {
  const out: GrantChange[] = [{ name, granted: grant }]
  if (grant) {
    const parent = permissions.find((p) => p.name === name)?.parent
    if (parent && !holds(parent)) out.push({ name: parent, granted: true })
  } else {
    for (const child of permissions) {
      if (child.parent === name && holds(child.name)) out.push({ name: child.name, granted: false })
    }
  }
  return out
}
