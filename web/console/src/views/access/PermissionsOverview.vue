<script setup lang="ts">
// 權限總覽: every permission the server defines (AUTH-074), by group, against
// every role, in one table the page's full width. Picking a permission opens
// what it is in full right under it. What a role is granted can be changed
// here by whoever holds roles.permissions:write (AUTH-070, after ABP's
// permission management), each permission they hold themselves.
//
// This was three boxes side by side: the groups as a list, the table, and
// the details of the picked permission -- the table got a third of the page.
import { computed, ref, watch } from 'vue'
import * as api from '../../api'
import type { PermissionDef, Role } from '../../api'
import AppIcon from '../../components/AppIcon.vue'
import InfoNote from '../../components/InfoNote.vue'
import Notice from '../../components/Notice.vue'
import SearchField from '../../components/SearchField.vue'
import { familyChanges } from '../../grants'
import { msg, t } from '../../i18n'
import type { Deferred } from '../../i18n'
import { hasPermission, requestError } from '../../requestState'
import { load as loadSession } from '../../session'
import {
  actionName, groupName, permissionDefinition, permissionName, relatedOf, roleName, scopeName,
} from '../../permissionText'
import { groupIcon } from './shared'

const props = defineProps<{ roles: Role[]; permissions: PermissionDef[]; selected: string; roleFilter: string }>()
const emit = defineEmits<{ select: [permission: string]; changed: [] }>()

const mayGrant = hasPermission('roles.permissions:write')
const busyRole = ref('')
const notice = ref<Deferred | string>('')
const noticeKind = ref<'ok' | 'error'>('ok')

/** toggleGrant grants or revokes one permission for a role, with its family. */
async function toggleGrant(role: Role, p: PermissionDef) {
  if (!mayGrant || busyRole.value || !hasPermission(p.name)) return
  const grant = !holds(role, p.name)
  busyRole.value = role.name
  try {
    await api.setGrants('role', role.name, familyChanges(props.permissions, (n) => holds(role, n), p.name, grant))
    notice.value = msg(grant ? 'permsGranted' : 'permsRevoked', { permission: permissionName(p.name), role: roleName(role.name) })
    noticeKind.value = 'ok'
    // The caller's own permissions may have moved with the role's.
    await loadSession()
    emit('changed')
  } catch (e) {
    notice.value = requestError(e)
    noticeKind.value = 'error'
  } finally {
    busyRole.value = ''
  }
}

const search = ref('')
const groupFilter = ref('')
const shownRole = ref(props.roleFilter)
watch(() => props.roleFilter, (v) => { shownRole.value = v })

const groups = computed(() => [...new Set(props.permissions.map((p) => p.group))])
const defined = computed(() => new Set(props.permissions.map((p) => p.name)))
const columns = computed(() => props.roles.filter((r) => !shownRole.value || r.name === shownRole.value))
const holds = (role: Role, code: string) => role.permissions.includes(code)
const countIn = (g: string) => props.permissions.filter((p) => p.group === g).length

const matching = computed(() => {
  const q = search.value.trim().toLowerCase()
  return props.permissions.filter((p) => !q || p.name.toLowerCase().includes(q)
    || permissionName(p.name).toLowerCase().includes(q) || permissionDefinition(p.name).toLowerCase().includes(q))
})
const tree = computed(() => groups.value
  .filter((g) => !groupFilter.value || g === groupFilter.value)
  .map((g) => ({ group: g, all: props.permissions.filter((p) => p.group === g), shown: matching.value.filter((p) => p.group === g) }))
  .filter((g) => g.shown.length > 0))

// Open: the chosen permission's group, else the first; a search or a group
// filter opens what it shows.
const open = ref(new Set<string>())
const first = props.permissions.find((p) => p.name === props.selected)?.group ?? groups.value[0]
if (first) open.value.add(first)
const narrowed = computed(() => search.value.trim() !== '' || groupFilter.value !== '')
const isOpen = (g: string) => narrowed.value || open.value.has(g)
function toggle(g: string) {
  if (open.value.has(g)) open.value.delete(g)
  else open.value.add(g)
}
const allOpen = computed(() => tree.value.every((g) => isOpen(g.group)))
function toggleAll() {
  if (allOpen.value) open.value.clear()
  else for (const g of groups.value) open.value.add(g)
}

/** pick opens a permission's details under its row, or closes them. */
function pick(code: string) {
  const def = props.permissions.find((p) => p.name === code)
  if (def) open.value.add(def.group)
  emit('select', props.selected === code ? '' : code)
}
const holdersOf = (code: string) => props.roles.filter((r) => holds(r, code))
const relatedTo = (code: string) => relatedOf(code, defined.value)

const copied = ref('')
async function copy(code: string) {
  try {
    await navigator.clipboard.writeText(code)
    copied.value = code
    window.setTimeout(() => { copied.value = '' }, 1500)
  } catch {
    // A browser that refuses the clipboard leaves the code on screen to select.
  }
}
</script>

<template>
  <InfoNote class="intro">{{ mayGrant ? t('permsIntroEditable') : t('permsIntro') }}</InfoNote>
  <Notice :message="notice" :kind="noticeKind" @dismiss="notice = ''" />

  <form class="toolbar" role="search" @submit.prevent>
    <SearchField v-model="search" :label="t('permsSearch')" />
    <label class="sr-only" for="perm-group-filter">{{ t('permsGroups') }}</label>
    <select id="perm-group-filter" v-model="groupFilter">
      <option value="">{{ t('permsAll') }} ({{ permissions.length }})</option>
      <option v-for="g in groups" :key="g" :value="g">{{ groupName(g) }} ({{ countIn(g) }})</option>
    </select>
    <label class="sr-only" for="perm-role-filter">{{ t('rolesFilterAllRoles') }}</label>
    <select id="perm-role-filter" v-model="shownRole">
      <option value="">{{ t('rolesFilterAllRoles') }}</option>
      <option v-for="r in roles" :key="r.name" :value="r.name">{{ roleName(r.name) }} ({{ r.name }})</option>
    </select>
    <span class="legend muted text-sm">
      <span><AppIcon name="check" :size="14" /> {{ t('permsLegendIn') }}</span>
      <span><AppIcon name="minus" :size="14" /> {{ t('permsLegendOut') }}</span>
    </span>
    <button type="button" @click="toggleAll">{{ allOpen ? t('permsCollapseAll') : t('permsExpandAll') }}</button>
  </form>

  <p v-if="!tree.length" class="empty">{{ t('permsNone') }}</p>
  <div v-else class="table-scroll table-scroll--bounded" tabindex="0" role="region" :aria-label="t('permsTitle')">
    <table class="table table--compact table--middle tree">
      <caption class="sr-only">{{ t('permsStructure', { count: permissions.length }) }}</caption>
      <thead>
        <tr>
          <th scope="col">{{ t('permsColPermission') }}</th>
          <th scope="col">{{ t('permsScope') }}</th>
          <th v-for="r in columns" :key="r.name" scope="col" class="tree__role">
            {{ r.name }}<span v-if="r.builtin" class="muted text-sm tree__builtin">{{ t('roleBuiltin') }}</span>
          </th>
        </tr>
      </thead>
      <tbody v-for="g in tree" :key="g.group">
        <tr class="tree__group">
          <th scope="rowgroup" colspan="2">
            <button type="button" class="tree__toggle" :aria-expanded="isOpen(g.group)" :disabled="narrowed" @click="toggle(g.group)">
              <AppIcon name="chevron" :size="14" class="tree__chevron" />
              <AppIcon :name="groupIcon(g.group)" :size="16" />
              {{ groupName(g.group) }} <span class="muted">({{ t('permsGroupCount', { count: g.all.length }) }})</span>
            </button>
          </th>
          <td v-for="r in columns" :key="r.name" class="tree__mark">
            <span class="tally" aria-hidden="true">{{ g.all.filter((p) => holds(r, p.name)).length }}/{{ g.all.length }}</span>
            <span class="sr-only">{{ t('permsRoleTally', { role: r.name, held: g.all.filter((p) => holds(r, p.name)).length, total: g.all.length }) }}</span>
          </td>
        </tr>
        <template v-if="isOpen(g.group)">
          <template v-for="p in g.shown" :key="p.name">
            <tr :class="{ 'is-selected': p.name === selected }">
              <td class="tree__perm">
                <button type="button" class="link tree__pick" :aria-expanded="p.name === selected"
                  :aria-controls="`perm-detail-${p.name}`" @click="pick(p.name)">
                  <span>{{ permissionName(p.name) }}</span>
                  <code class="perm-code">{{ p.name }}</code>
                </button>
              </td>
              <td><span class="tag">{{ scopeName(p.scope) }}</span></td>
              <td v-for="r in columns" :key="r.name" class="tree__mark">
                <button v-if="mayGrant" type="button" class="mark mark--button" :class="{ 'mark--in': holds(r, p.name) }"
                  :aria-pressed="holds(r, p.name)"
                  :aria-label="t('permsToggleFor', { permission: permissionName(p.name), role: r.name })"
                  :title="hasPermission(p.name) ? undefined : t('permsNotHeld')"
                  :disabled="!!busyRole || !hasPermission(p.name)" @click="toggleGrant(r, p)">
                  <AppIcon :name="holds(r, p.name) ? 'check' : 'minus'" :size="16" />
                </button>
                <span v-else-if="holds(r, p.name)" class="mark mark--in" role="img" :aria-label="t('permsIncludedIn', { role: r.name })"><AppIcon name="check" :size="16" /></span>
                <span v-else class="mark" role="img" :aria-label="t('permsNotIncludedIn', { role: r.name })"><AppIcon name="minus" :size="16" /></span>
              </td>
            </tr>
            <tr v-if="p.name === selected" class="detail-row">
              <td :colspan="2 + columns.length">
                <div :id="`perm-detail-${p.name}`" class="detail" role="region"
                  :aria-label="`${t('permsDetail')}: ${permissionName(p.name)}`">
                  <dl class="facts">
                    <dt>{{ t('permsDefinition') }}</dt><dd>{{ permissionDefinition(p.name) || '—' }}</dd>
                    <dt>{{ t('permsGroup') }}</dt><dd>{{ groupName(p.group) }}</dd>
                    <dt>{{ t('permsAction') }}</dt><dd>{{ actionName(p.name) }}</dd>
                    <dt>{{ t('permsScope') }}</dt><dd>{{ scopeName(p.scope) }}</dd>
                    <dt>{{ t('permsRolesWith') }}</dt>
                    <dd>
                      <span v-if="!holdersOf(p.name).length" class="muted">{{ t('permsRoleNone') }}</span>
                      <span v-for="r in holdersOf(p.name)" :key="r.name" class="tag">{{ roleName(r.name) }}</span>
                    </dd>
                    <template v-if="relatedTo(p.name).length">
                      <dt>{{ t('permsRelated') }}</dt>
                      <dd>
                        <button v-for="code in relatedTo(p.name)" :key="code" type="button" class="link" @click="pick(code)">
                          <code class="tag tag--code">{{ code }}</code> {{ permissionName(code) }}
                        </button>
                      </dd>
                    </template>
                  </dl>
                  <p v-if="relatedTo(p.name).length" class="muted text-sm">{{ t('permsAnyNote', { group: groupName(p.group) }) }}</p>
                  <button type="button" class="copy" @click="copy(p.name)">
                    <AppIcon :name="copied === p.name ? 'check' : 'copy'" :size="16" />{{ copied === p.name ? t('permsCopied') : t('permsCopy') }}
                  </button>
                </div>
              </td>
            </tr>
          </template>
        </template>
      </tbody>
    </table>
  </div>
  <p class="foot muted text-sm">{{ t('permsStructure', { count: permissions.length }) }} · {{ t('rolesRemoteNoteFull') }}</p>
</template>

<style scoped>
.intro { margin-bottom: var(--space-4); }
.legend { display: inline-flex; gap: var(--space-3); margin-left: auto; }
.legend span { display: inline-flex; align-items: center; gap: var(--space-1); }
.tree__role { text-align: center; white-space: nowrap; }
.tree__builtin { display: block; font-weight: 400; }
.tree__group th, .tree__group td { background: var(--c-surface-sunken); }
/* Each group is its own tbody, and the shared table drops the line under the
   last row of a tbody, the cells only: a closed group lost it under its
   tallies but kept it under its name. The line runs the whole row, and only
   the table's last row goes without, where the frame closes it. */
.tree tbody:not(:last-child) tr:last-child td { border-bottom: 1px solid var(--c-line); }
.tree tbody:last-child tr:last-child th { border-bottom: none; }
.tree__toggle { display: inline-flex; align-items: center; gap: var(--space-2); border: 0; background: none; padding: 0; font-weight: 600; min-height: 2.25rem; color: var(--c-text); }
.tree__toggle:disabled { opacity: 1; }
.tree__toggle[aria-expanded="true"] .tree__chevron { transform: rotate(90deg); }
.tree__perm { padding-left: var(--space-6); }
.tree__pick { display: grid; text-align: left; gap: 0; }
.perm-code { font-family: var(--font-mono); font-size: var(--text-xs); color: var(--c-text-muted); overflow-wrap: anywhere; }
.tree__mark { text-align: center; }
.mark { display: inline-flex; color: var(--c-text-muted); }
.mark--in { color: var(--c-accent); }
.mark--button { justify-content: center; align-items: center; min-width: 32px; min-height: 32px; padding: 0; border: 1px solid transparent; border-radius: var(--radius-2); background: transparent; cursor: pointer; }
.mark--button:hover:not(:disabled) { border-color: var(--c-line-strong); }
.mark--button:disabled { cursor: not-allowed; opacity: .55; }
.tally { font-size: var(--text-xs); padding: 0 var(--space-2); border: 1px solid var(--c-line-strong); border-radius: var(--radius-pill); }
tr.is-selected td { background: var(--c-selected); }
.detail-row td { background: var(--c-surface-sunken); padding: var(--space-3) var(--space-4) var(--space-3) var(--space-6); }
.detail { display: grid; gap: var(--space-2); }
.facts { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: var(--space-2) var(--space-4); font-size: var(--text-sm); margin: 0; }
.facts dt { color: var(--c-text-muted); }
.facts dd { margin: 0; display: flex; flex-wrap: wrap; gap: var(--space-1) var(--space-2); align-items: center; }
.copy { justify-self: start; display: inline-flex; align-items: center; gap: var(--space-1); }
.foot { margin-top: var(--space-3); }
</style>
