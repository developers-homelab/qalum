<script setup lang="ts">
// Access is 存取管理: the accounts, the sign-ups awaiting approval, the
// roles, every permission, and the trail of role changes, each a tab that
// appears to whoever holds its permission. It replaced three menu entries
// (使用者, 待核准, 角色與權限) that were three ways into the same accounts.
//
// The tab is the path (/access/users, /access/pending ...), as the settings
// scope is; what a tab shows first -- a role, a permission -- is the query,
// so a link can open it.
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import type { RouteLocationRaw } from 'vue-router'
import * as api from '../api'
import type { PermissionDef, Role } from '../api'
import Notice from '../components/Notice.vue'
import PageHeader from '../components/PageHeader.vue'
import TabBar from '../components/TabBar.vue'
import type { TabItem } from '../components/TabBar.vue'
import { msg, t } from '../i18n'
import type { Deferred, Messages } from '../i18n'
import { readAll } from '../paging'
import { hasPermission, useRequestState } from '../requestState'
import AccessUsers from './access/AccessUsers.vue'
import PendingUsers from './access/PendingUsers.vue'
import PermissionsOverview from './access/PermissionsOverview.vue'
import RoleDetail from './access/RoleDetail.vue'
import RoleChanges from './access/RoleChanges.vue'
import RolesOverview from './access/RolesOverview.vue'
import UserDetail from './access/UserDetail.vue'
import { accessTabs } from './access/tabs'
import { pendingCount } from './access/shared'

const route = useRoute()
const router = useRouter()

const tabs = computed(() => accessTabs())
const active = computed(() => String(route.meta.tab ?? ''))
const tabItems = computed<TabItem[]>(() => tabs.value.map((tab) => ({
  id: tab.id,
  label: t(tab.label),
  ...(tab.id === 'pending' ? { count: pendingCount.value, countLabel: t('accessPendingCount', { count: pendingCount.value ?? 0 }) } : {}),
})))

const subs: Record<string, keyof Messages> = {
  users: 'accessSubUsers',
  pending: 'pendingUsersIntro',
  roles: 'rolesOverviewSub',
  permissions: 'accessSubPermissions',
  changes: 'changesSub',
}
const sub = computed(() => (subs[active.value] ? t(subs[active.value]) : ''))

function select(id: string) {
  const tab = tabs.value.find((x) => x.id === id)
  if (tab && tab.route !== route.name) void router.push({ name: tab.route })
}

const query = (name: string) => (typeof route.query[name] === 'string' ? (route.query[name] as string) : '')
/** pick changes what the open tab shows first, without a history entry. */
function pick(name: string, value: string) {
  void router.replace({ query: value ? { [name]: value } : {} })
}

// The roles and the permissions are small, and set by configuration: read
// whole (CN-044), once, for every tab that names them. Reading them needs
// roles:assign; the users tab does without them, with no role filter.
const mayReadRoles = hasPermission('roles:assign')
const roles = ref<Role[]>([])
const permissions = ref<PermissionDef[]>([])
const catalog = useRequestState()
async function loadCatalog() {
  if (!mayReadRoles) return
  await catalog.run(async () => {
    const [r, p] = await Promise.all([
      readAll(async (cursor) => {
        const body = await api.listRoles({ cursor, limit: 200 })
        return { items: body.roles, next: body.next_cursor }
      }, (x) => x.name),
      readAll(async (cursor) => {
        const body = await api.listPermissions({ cursor, limit: 200 })
        return { items: body.permissions, next: body.next_cursor }
      }, (x) => x.name),
    ])
    roles.value = r
    permissions.value = p
  })
}
const needsCatalog = computed(() => ['roles', 'permissions'].includes(active.value))

// What a change that moved to another page says there: a role created opens
// its page, a role deleted goes back to the list. Leaving that page clears it.
const flash = ref<Deferred | string>('')
watch(() => route.fullPath, () => { flash.value = '' })
async function go(to: RouteLocationRaw, said: Deferred | string, replace = false) {
  await loadCatalog()
  await (replace ? router.replace(to) : router.push(to))
  flash.value = said
}
const roleCreated = (name: string) => go({ name: 'access-role', params: { name } }, msg('roleCreated', { name }))
const roleRenamed = (name: string) => go({ name: 'access-role', params: { name } }, msg('roleUpdated', { name }), true)
const roleDeleted = (name: string) => go({ name: 'access-roles' }, msg('roleDeleted', { name }))

// The header's action belongs to the open tab: a new account, a new role.
const creating = ref(false)
watch(() => route.name, () => { creating.value = false })
const action = computed(() => {
  if (route.name === 'access-users' && hasPermission('users:create')) return { label: t('newUser'), controls: 'create-user' }
  if (route.name === 'access-roles' && hasPermission('roles:write')) return { label: t('roleCreate'), controls: 'role-create' }
  return null
})

// The pending count on the approvals tab is the menu's: it reads it on every
// page, and the queue tells it what it read.
onMounted(() => { void loadCatalog() })
</script>

<template>
  <PageHeader :title="t('uiSectionAccess')" :sub="sub">
    <template v-if="action" #actions>
      <button type="button" class="primary" :aria-expanded="creating" :aria-controls="action.controls"
        @click="creating = !creating">{{ action.label }}</button>
    </template>
  </PageHeader>

  <TabBar :tabs="tabItems" :active="active" :label="t('accessTabsLabel')" id-prefix="access-tab"
    panel="access-panel" @select="select" />

  <section id="access-panel" role="tabpanel" :aria-labelledby="`access-tab-${active}`">
    <template v-if="needsCatalog">
      <Notice :message="catalog.error.value" kind="error" :retry="catalog.failed.value && !catalog.refreshing.value"
        @dismiss="catalog.error.value = ''" @retry="loadCatalog()" />
      <p v-if="catalog.stale.value" class="muted text-sm" role="status">{{ t('uxStale') }}</p>
      <p v-if="catalog.loading.value" class="empty">{{ t('loading') }}</p>
    </template>

    <AccessUsers v-if="route.name === 'access-users'" v-model:creating="creating" :roles="roles" />
    <UserDetail v-else-if="route.name === 'access-user'" :id="String(route.params.id)" :roles="roles"
      :permissions="permissions" @changed="loadCatalog" />
    <PendingUsers v-else-if="route.name === 'access-pending'" />
    <template v-else-if="catalog.loaded.value">
      <Notice :message="flash" @dismiss="flash = ''" />
      <RolesOverview
        v-if="route.name === 'access-roles'"
        v-model:creating="creating"
        :roles="roles"
        @created="roleCreated"
      />
      <RoleDetail
        v-else-if="route.name === 'access-role'"
        :name="String(route.params.name)"
        :roles="roles"
        :permissions="permissions"
        @changed="loadCatalog"
        @renamed="roleRenamed"
        @deleted="roleDeleted"
      />
      <PermissionsOverview
        v-else-if="route.name === 'access-permissions'"
        :roles="roles"
        :permissions="permissions"
        :selected="query('permission')"
        :role-filter="query('role')"
        @select="(permission) => pick('permission', permission)"
        @changed="loadCatalog"
      />
    </template>
    <RoleChanges
      v-if="route.name === 'access-changes'"
      :roles="roles"
      :user="query('user')"
      @role="(role) => router.push({ name: 'access-role', params: { name: role } })"
    />
  </section>
</template>
