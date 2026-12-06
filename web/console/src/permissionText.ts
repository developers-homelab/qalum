// permissionText.ts puts words to what the server only names: a permission's
// code, its group, its scope and its action, and the built-in roles. A name
// the console has no words for -- a permission added on the server before the
// console, a role an operator defined -- shows as itself.
import { locale } from './i18n'
import type { LocaleName } from './i18n'
import {
  actionNameEn, actionNameJa, actionNameZhTW,
  groupNameEn, groupNameJa, groupNameZhTW,
  permissionTextEn, permissionTextJa, permissionTextZhTW,
  roleTextEn, roleTextJa, roleTextZhTW,
  scopeNameEn, scopeNameJa, scopeNameZhTW,
} from './locales/roles'
import type { PermissionText } from './locales/roles'

type Table = Record<string, string>
interface Words {
  permission: Record<string, PermissionText>
  group: Table
  action: Table
  scope: Table
  role: Record<string, { name: string; description: string }>
}

const words: Record<LocaleName, Words> = {
  en: { permission: permissionTextEn, group: groupNameEn, action: actionNameEn, scope: scopeNameEn, role: roleTextEn },
  'zh-TW': { permission: permissionTextZhTW, group: groupNameZhTW, action: actionNameZhTW, scope: scopeNameZhTW, role: roleTextZhTW },
  ja: { permission: permissionTextJa, group: groupNameJa, action: actionNameJa, scope: scopeNameJa, role: roleTextJa },
}

const current = (): Words => words[locale.value] ?? words.en
const has = (o: object, k: string) => Object.prototype.hasOwnProperty.call(o, k)

/** permissionName is what a permission is called; its code when unknown. */
export function permissionName(code: string): string {
  const w = current().permission
  return has(w, code) ? w[code].name : code
}

/** permissionDefinition says what a permission does; empty when unknown. */
export function permissionDefinition(code: string): string {
  const w = current().permission
  return has(w, code) ? w[code].definition : ''
}

export function groupName(group: string): string {
  const w = current().group
  return has(w, group) ? w[group] : group
}

export function scopeName(scope: string): string {
  const w = current().scope
  return has(w, scope) ? w[scope] : scope
}

/** actionOf is the action part of `資源:動作` (AUTH-073), without `.any`. */
export function actionOf(code: string): string {
  const action = code.slice(code.indexOf(':') + 1)
  return action.endsWith('.any') ? action.slice(0, -'.any'.length) : action
}

export function actionName(code: string): string {
  const w = current().action
  const action = actionOf(code)
  return has(w, action) ? w[action] : action
}

/** roleName is a built-in role in words, or the role's own name. */
export function roleName(name: string): string {
  const w = current().role
  return has(w, name) ? w[name].name : name
}

/** roleDescription is a built-in role's description in words, or the one the
 * server stores with it. */
export function roleDescription(name: string, stored = ''): string {
  const w = current().role
  return has(w, name) ? w[name].description : stored
}

/** relatedOf is the other half of an own/`.any` pair (AUTH-073), when the
 * server defines it. */
export function relatedOf(code: string, defined: Set<string>): string[] {
  const other = code.endsWith('.any') ? code.slice(0, -'.any'.length) : `${code}.any`
  return defined.has(other) ? [other] : []
}
