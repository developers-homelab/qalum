<script setup lang="ts">
// One role's page: what it is, every permission it includes (grouped as the
// server defines them, AUTH-074) and who holds it, each the full width of the
// page. A custom role is renamed, described and deleted here (roles:write);
// a built-in one cannot be.
import { computed, onUnmounted, ref, watch } from 'vue'
import * as api from '../../api'
import type { PermissionDef, Principal, Role } from '../../api'
import AppIcon from '../../components/AppIcon.vue'
import InfoNote from '../../components/InfoNote.vue'
import LoadMore from '../../components/LoadMore.vue'
import Notice from '../../components/Notice.vue'
import SearchField from '../../components/SearchField.vue'
import { ask } from '../../confirm'
import { familyChanges } from '../../grants'
import { msg, t } from '../../i18n'
import type { Deferred } from '../../i18n'
import { usePagedList } from '../../paging'
import { groupName, permissionName, roleDescription, roleName, scopeName } from '../../permissionText'
import { hasPermission, requestError, useRequestState } from '../../requestState'
import { load as loadSession } from '../../session'
import { groupIcon, nameOf, statusLabel, statusTag } from './shared'

const props = defineProps<{ name: string; roles: Role[]; permissions: PermissionDef[] }>()
const emit = defineEmits<{ changed: []; renamed: [name: string]; deleted: [name: string] }>()

const role = computed(() => props.roles.find((r) => r.name === props.name))

// --- its permissions: every one the server defines, checked where granted ---
// Seeing a role's permissions and changing them are one place (after ABP's
// permission management): they used to be two tabs, the change made in the
// permission matrix with the role's column filtered out of the others.
const mayGrant = hasPermission('roles.permissions:write')
const permSearch = ref('')
const onlyHeld = ref(!mayGrant)
const holds = (code: string) => role.value?.permissions.includes(code) ?? false
const groups = computed(() => {
  const q = permSearch.value.trim().toLowerCase()
  const order = [...new Set(props.permissions.map((p) => p.group))]
  return order.map((group) => {
    const all = props.permissions.filter((p) => p.group === group)
    const shown = all.filter((p) => (!onlyHeld.value || holds(p.name))
      && (!q || p.name.toLowerCase().includes(q) || permissionName(p.name).toLowerCase().includes(q)))
    return { group, held: all.filter((p) => holds(p.name)).length, total: all.length, shown }
  }).filter((g) => g.shown.length)
})
const granting = ref(false)

/** toggleGrant grants or revokes one permission, its family moving with it:
 * the parent comes along on a grant, the permissions under it on a revoke
 * (AUTH-074, AUTH-075). The box shows what the server holds; only its answer
 * moves it. */
async function toggleGrant(p: PermissionDef, event: Event) {
  const box = event.target as HTMLInputElement
  const current = role.value
  box.checked = holds(p.name)
  if (!current || !mayGrant || granting.value || !hasPermission(p.name)) return
  const grant = !holds(p.name)
  granting.value = true
  try {
    await api.setGrants('role', current.name, familyChanges(props.permissions, holds, p.name, grant))
    notice.value = msg(grant ? 'permsGranted' : 'permsRevoked', { permission: permissionName(p.name), role: roleName(current.name) })
    noticeKind.value = 'ok'
    // The reader's own permissions may have moved with the role's.
    await loadSession()
    emit('changed')
  } catch (e) {
    notice.value = requestError(e)
    noticeKind.value = 'error'
  } finally {
    granting.value = false
  }
}

// --- who holds it, a page at a time (users:read) ---
const mayReadUsers = hasPermission('users:read')
const holderSearch = ref('')
const holders = ref<Principal[]>([])
const holderState = useRequestState()
const paged = usePagedList(holders, holderState.run, async (cursor) => {
  const body = await api.listUsers({ role: props.name, q: holderSearch.value.trim() || undefined, cursor })
  return { items: body.users, next: body.next_cursor }
}, (p) => p.id)
let timer: number | undefined
function reloadHolders(delay = 0) {
  window.clearTimeout(timer)
  if (!mayReadUsers) return
  timer = window.setTimeout(() => {
    paged.reset()
    void paged.load()
  }, delay)
}
watch(() => props.name, () => reloadHolders(), { immediate: true })
watch(holderSearch, () => reloadHolders(250))
onUnmounted(() => window.clearTimeout(timer))

// --- a custom role's name, description and existence (roles:write) ---
const mayWrite = hasPermission('roles:write')
const busy = ref<'save' | 'delete' | null>(null)
const notice = ref<Deferred | string>('')
const noticeKind = ref<'ok' | 'error'>('ok')
const editing = ref(false)
const form = ref({ name: '', description: '' })
watch(() => props.name, () => { editing.value = false })

function openEdit() {
  if (!role.value) return
  form.value = { name: role.value.name, description: role.value.description ?? '' }
  editing.value = true
}
async function save() {
  const current = role.value
  if (!mayWrite || busy.value || !current || current.builtin || !form.value.name.trim()) return
  busy.value = 'save'
  try {
    const body = await api.updateRole(current.name, { name: form.value.name.trim(), description: form.value.description.trim() })
    editing.value = false
    // A new name is a new address; the page says so once it is there.
    if (body.role.name !== current.name) {
      emit('renamed', body.role.name)
      return
    }
    notice.value = msg('roleUpdated', { name: body.role.name })
    noticeKind.value = 'ok'
    emit('changed')
  } catch (e) {
    notice.value = requestError(e)
    noticeKind.value = 'error'
  } finally {
    busy.value = null
  }
}
async function remove() {
  const current = role.value
  if (!mayWrite || busy.value || !current || current.builtin) return
  if (!(await ask({ message: msg('roleDeleteConfirm', { name: current.name, count: current.user_count }), confirmLabel: msg('roleDelete'), danger: true }))) return
  busy.value = 'delete'
  try {
    await api.deleteRole(current.name)
    emit('deleted', current.name)
  } catch (e) {
    notice.value = requestError(e)
    noticeKind.value = 'error'
  } finally {
    busy.value = null
  }
}
</script>

<template>
  <RouterLink class="back" :to="{ name: 'access-roles' }"><AppIcon name="arrow" :size="16" class="back__icon" />{{ t('accessBackToRoles') }}</RouterLink>
  <Notice :message="notice" :kind="noticeKind" @dismiss="notice = ''" />

  <p v-if="!role" class="empty">{{ t('accessRoleGone') }}</p>
  <div v-else id="role-detail">
    <div class="head">
      <div class="head__text">
        <h2 id="role-title">{{ roleName(role.name) }}</h2>
        <code class="tag tag--code">{{ role.name }}</code>
        <span v-if="role.builtin" class="tag tag--accent"><AppIcon name="lock" :size="12" />{{ t('roleBuiltin') }}</span>
      </div>
      <div v-if="mayWrite && !role.builtin" class="actions">
        <button type="button" :disabled="!!busy" :aria-expanded="editing" aria-controls="role-edit"
          @click="editing ? (editing = false) : openEdit()">{{ editing ? t('cancel') : t('roleEdit') }}</button>
        <button type="button" class="danger" :disabled="!!busy" :aria-busy="busy === 'delete'" @click="remove">{{ t('roleDelete') }}</button>
      </div>
    </div>
    <p class="muted">{{ roleDescription(role.name, role.description) }}</p>
    <p v-if="role.builtin" class="muted text-sm">{{ t('rolesBuiltinNote') }}</p>

    <form v-if="editing && mayWrite && !role.builtin" id="role-edit" class="edit panel"
      :aria-label="t('roleEditTitle', { name: role.name })" @submit.prevent="save">
      <label class="field">
        <span>{{ t('roleNameLabel') }}</span>
        <input v-model="form.name" type="text" maxlength="64" required />
      </label>
      <label class="field">
        <span>{{ t('roleDescriptionLabel') }}</span>
        <input v-model="form.description" type="text" maxlength="256" />
      </label>
      <button class="primary" type="submit" :disabled="!!busy || !form.name.trim()" :aria-busy="busy === 'save'">
        {{ busy === 'save' ? t('saving') : t('save') }}
      </button>
    </form>

    <p class="links">
      <RouterLink :to="{ name: 'access-permissions', query: { role: role.name } }">{{ t('rolesCompare') }}</RouterLink>
      <RouterLink v-if="mayReadUsers" :to="{ name: 'access-users', query: { role: role.name } }">{{ t('rolesGoAssign') }}</RouterLink>
    </p>

    <section class="block" aria-labelledby="role-perms-title">
      <h3 id="role-perms-title">{{ t('rolesIncluded') }} <span class="count">{{ role.permissions.length }} / {{ permissions.length }}</span></h3>
      <p class="muted text-sm">{{ mayGrant ? t('accessRolePermsEditable') : t('permsIntro') }}</p>
      <form class="toolbar" role="search" @submit.prevent>
        <SearchField v-model="permSearch" :label="t('rolesSearchPerms')" />
        <label class="check">
          <input v-model="onlyHeld" type="checkbox" />
          <span>{{ t('accessOnlyHeld') }}</span>
        </label>
      </form>
      <p v-if="!groups.length" class="empty">{{ t('rolesNoPermsMatch') }}</p>
      <div v-else class="table-scroll table-scroll--bounded" tabindex="0" role="region" :aria-label="t('rolesIncluded')">
        <table class="table table--compact table--middle perm-table">
          <caption class="sr-only">{{ t('rolesIncluded') }}</caption>
          <thead>
            <tr>
              <th scope="col">{{ t('rolesColPermission') }}</th>
              <th scope="col" class="perm-table__scope">{{ t('rolesColScope') }}</th>
            </tr>
          </thead>
          <tbody v-for="g in groups" :key="g.group">
            <tr class="perm-table__group">
              <th scope="rowgroup" colspan="2">
                <span class="group-name"><AppIcon :name="groupIcon(g.group)" :size="16" />{{ groupName(g.group) }}
                  <span class="count">{{ g.held }} / {{ g.total }}</span></span>
              </th>
            </tr>
            <tr v-for="p in g.shown" :key="p.name" :class="{ 'is-held': holds(p.name) }">
              <td>
                <label v-if="mayGrant" class="perm">
                  <input type="checkbox" :checked="holds(p.name)" :disabled="granting || !hasPermission(p.name)"
                    :aria-label="t('permsToggleFor', { permission: permissionName(p.name), role: role.name })"
                    @change="toggleGrant(p, $event)" />
                  <span class="perm__text">
                    <span>{{ permissionName(p.name) }}</span>
                    <code class="perm-code">{{ p.name }}</code>
                    <span v-if="!hasPermission(p.name)" class="muted text-xs">{{ t('permsNotHeld') }}</span>
                  </span>
                </label>
                <span v-else class="perm">
                  <span v-if="holds(p.name)" class="mark mark--in" role="img" :aria-label="t('permsIncludedIn', { role: role.name })"><AppIcon name="check" :size="16" /></span>
                  <span v-else class="mark" role="img" :aria-label="t('permsNotIncludedIn', { role: role.name })"><AppIcon name="minus" :size="16" /></span>
                  <span class="perm__text">
                    <span>{{ permissionName(p.name) }}</span>
                    <code class="perm-code">{{ p.name }}</code>
                  </span>
                </span>
              </td>
              <td class="perm-table__scope"><span class="tag">{{ scopeName(p.scope) }}</span></td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>

    <section class="block" aria-labelledby="role-holders-title">
      <div class="block__head">
        <h3 id="role-holders-title">{{ t('rolesAssigned') }} <span class="count">{{ role.user_count }}</span></h3>
        <SearchField v-if="mayReadUsers" v-model="holderSearch" :label="t('rolesSearchUsers')" />
      </div>
      <p v-if="!mayReadUsers" class="muted text-sm">{{ t('uxRolesNeedUsers') }}</p>
      <template v-else>
        <Notice :message="holderState.error.value" kind="error" @dismiss="holderState.error.value = ''" />
        <p v-if="holderState.loading.value" class="empty">{{ t('loading') }}</p>
        <p v-else-if="!holders.length" class="empty">{{ t('rolesNoUsers') }}</p>
        <div v-else class="table-scroll table-scroll--bounded" tabindex="0" role="region" :aria-label="t('rolesAssigned')">
          <table class="table table--compact table--middle">
            <caption class="sr-only">{{ t('rolesAssigned') }}</caption>
            <thead>
              <tr>
                <th scope="col">{{ t('colUser') }}</th>
                <th scope="col">{{ t('colStatus') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="p in holders" :key="p.id">
                <td>
                  <RouterLink :to="{ name: 'access-user', params: { id: p.id } }">{{ nameOf(p) }}</RouterLink>
                  <span class="cell-sub id">{{ api.identityOf(p) }}</span>
                </td>
                <td><span :class="statusTag(p.status)">{{ statusLabel(p.status) }}</span></td>
              </tr>
            </tbody>
          </table>
        </div>
        <LoadMore :cursor="paged.cursor.value" :loading="paged.loadingMore.value" @more="paged.loadMore()" />
      </template>
    </section>

    <InfoNote tone="quiet" class="foot">{{ t('rolesMergeBody') }} {{ t('rolesRemoteNote') }}</InfoNote>
  </div>
</template>

<style scoped>
.back {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  min-height: 2.75rem;
  margin-bottom: var(--space-2);
}

.back__icon {
  transform: scaleX(-1);
}

.head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
}

.head__text {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
}

.head__text h2 {
  font-size: var(--text-xl);
}

.edit {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(14rem, 1fr));
  gap: var(--space-3);
  align-items: end;
  margin-top: var(--space-3);
}

.links {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-4);
  margin-top: var(--space-3);
}

/* Parts divided by a rule and a heading, each the page's full width. */
.block {
  display: grid;
  gap: var(--space-3);
  margin-top: var(--space-5);
  padding-top: var(--space-4);
  border-top: 1px solid var(--c-line);
  min-width: 0;
}

.block__head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
}

.block__head h3 {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.block__head .search-field {
  flex: 0 1 22rem;
}

.block > h3 {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.block .toolbar {
  margin-bottom: 0;
}

.perm-table__group th {
  background: var(--c-surface-sunken);
  font-weight: 600;
}

/* Each group is its own tbody; the line under a tbody's last row is put back. */
.perm-table tbody:not(:last-child) tr:last-child td {
  border-bottom: 1px solid var(--c-line);
}

.group-name {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
}

.perm-table__scope {
  text-align: right;
  white-space: nowrap;
}

.perm {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding-left: var(--space-4);
  cursor: pointer;
}

.perm__text {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 0 var(--space-2);
  min-width: 0;
}

.mark {
  display: inline-flex;
  color: var(--c-text-muted);
}

.mark--in {
  color: var(--c-accent);
}

.perm-code {
  font-family: var(--font-mono);
  font-size: var(--text-xs);
  color: var(--c-text-muted);
  overflow-wrap: anywhere;
}

.foot {
  margin-top: var(--space-5);
}
</style>
