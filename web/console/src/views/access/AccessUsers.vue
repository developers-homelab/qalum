<script setup lang="ts">
// 使用者: every account, found by name, role and status. Picking one opens
// its page, where everything about it is changed -- status, roles, the
// permissions granted to it, its keys.
//
// This was two lists: the users page, with a status filter and its actions on
// every row, and the assignments tab of 角色與權限, with a search and a role
// filter. They listed the same accounts from the same endpoint.
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import * as api from '../../api'
import type { Principal, Role } from '../../api'
import LoadMore from '../../components/LoadMore.vue'
import Notice from '../../components/Notice.vue'
import SearchField from '../../components/SearchField.vue'
import { msg, t } from '../../i18n'
import type { Deferred } from '../../i18n'
import { usePagedList } from '../../paging'
import { roleName } from '../../permissionText'
import { hasPermission, requestError, useRequestState } from '../../requestState'
import { nameOf, statusLabel, statusTag } from './shared'

const props = defineProps<{ roles: Role[]; creating: boolean }>()
const emit = defineEmits<{ 'update:creating': [open: boolean] }>()

const route = useRoute()
const router = useRouter()
const fromQuery = (name: string) => (typeof route.query[name] === 'string' ? (route.query[name] as string) : '')

// The filters are in the address, so coming back from a user's page finds
// the list as it was left.
const search = ref(fromQuery('q'))
const roleFilter = ref(fromQuery('role'))
const statusFilter = ref(fromQuery('status'))

const users = ref<Principal[]>([])
const { loading, refreshing, loaded, failed, stale, error, run } = useRequestState()
const paged = usePagedList(users, run, async (cursor) => {
  const body = await api.listUsers({
    q: search.value.trim() || undefined,
    role: roleFilter.value || undefined,
    status: statusFilter.value || undefined,
    cursor,
  })
  return { items: body.users, next: body.next_cursor }
}, (p) => p.id)

// A filter changed while a page is being read is read again once that read
// ends: the request state runs one read at a time and drops the rest, and the
// list would otherwise stay on the filter before.
let again = false
async function readFiltered() {
  if (refreshing.value) {
    again = true
    return
  }
  paged.reset()
  await paged.load()
}
watch(refreshing, (reading) => {
  if (reading || !again) return
  again = false
  void readFiltered()
})

let timer: number | undefined
function reload(delay = 0) {
  window.clearTimeout(timer)
  timer = window.setTimeout(() => {
    void router.replace({
      query: {
        ...(search.value.trim() ? { q: search.value.trim() } : {}),
        ...(roleFilter.value ? { role: roleFilter.value } : {}),
        ...(statusFilter.value ? { status: statusFilter.value } : {}),
      },
    })
    void readFiltered()
  }, delay)
}
watch([roleFilter, statusFilter], () => reload())
watch(search, () => reload(250))
onMounted(() => void readFiltered())
onUnmounted(() => window.clearTimeout(timer))

const filtered = computed(() => !!(search.value.trim() || roleFilter.value || statusFilter.value))

// --- a new account (users:create) ---
const busy = ref(false)
const notice = ref<Deferred | string>('')
const noticeKind = ref<'ok' | 'error'>('ok')
const form = ref({ username: '', password: '', display_name: '', is_admin: false })

async function create() {
  if (busy.value || !hasPermission('users:create')) return
  busy.value = true
  try {
    const body = await api.createUser({
      username: form.value.username,
      password: form.value.password,
      display_name: form.value.display_name || undefined,
      ...(hasPermission('roles:assign') ? { is_admin: form.value.is_admin } : {}),
    })
    notice.value = msg('userCreated', { name: nameOf(body.principal) })
    noticeKind.value = 'ok'
    emit('update:creating', false)
    form.value = { username: '', password: '', display_name: '', is_admin: false }
    await readFiltered()
  } catch (e) {
    notice.value = requestError(e)
    noticeKind.value = 'error'
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <Notice :message="notice" :kind="noticeKind" @dismiss="notice = ''" />

  <form v-if="props.creating && hasPermission('users:create')" id="create-user" class="create panel"
    :aria-label="t('newUser')" @submit.prevent="create">
    <label class="field">
      <span>{{ t('username') }}</span>
      <input v-model="form.username" type="text" autocomplete="username" required />
    </label>
    <label class="field">
      <span id="create-password-label">{{ t('password') }}</span>
      <input v-model="form.password" aria-labelledby="create-password-label" type="password" autocomplete="new-password" required minlength="8" maxlength="256" aria-describedby="create-password-rule" />
      <small id="create-password-rule" class="muted">{{ t('passwordRule') }}</small>
    </label>
    <label class="field">
      <span>{{ t('displayName') }}</span>
      <input v-model="form.display_name" type="text" maxlength="128" />
    </label>
    <label v-if="hasPermission('roles:assign')" class="check create__check">
      <input v-model="form.is_admin" type="checkbox" />
      <span>{{ t('makeAdmin') }}</span>
    </label>
    <div class="create__actions">
      <button class="primary" type="submit" :disabled="busy">{{ busy ? t('creating') : t('create') }}</button>
      <button type="button" class="link" :disabled="busy" @click="emit('update:creating', false)">{{ t('cancel') }}</button>
    </div>
  </form>

  <form class="toolbar" role="search" @submit.prevent="reload()">
    <SearchField v-model="search" :label="t('rolesUserSearch')" />
    <template v-if="roles.length">
      <label class="sr-only" for="users-role-filter">{{ t('rolesFilterAllRoles') }}</label>
      <select id="users-role-filter" v-model="roleFilter">
        <option value="">{{ t('rolesFilterAllRoles') }}</option>
        <option v-for="r in roles" :key="r.name" :value="r.name">{{ roleName(r.name) }} ({{ r.name }})</option>
      </select>
    </template>
    <label class="sr-only" for="users-status-filter">{{ t('colStatus') }}</label>
    <select id="users-status-filter" v-model="statusFilter">
      <option value="">{{ t('rolesFilterAllStatus') }}</option>
      <option value="active">{{ t('statusActive') }}</option>
      <option value="suspended">{{ t('statusSuspended') }}</option>
      <option value="pending_approval">{{ t('rolesStatusPending') }}</option>
    </select>
    <span class="toolbar__count">{{ t('rolesLoaded', { count: users.length }) }}</span>
    <button type="button" :disabled="refreshing" @click="paged.load()">{{ t('refresh') }}</button>
  </form>

  <Notice :message="error" kind="error" :retry="failed && !refreshing" @dismiss="error = ''" @retry="paged.load()" />
  <p v-if="stale" class="muted text-sm" role="status">{{ t('uxStale') }}</p>
  <p v-if="loading" class="empty">{{ t('loading') }}</p>
  <template v-else-if="loaded">
    <p v-if="!users.length" class="empty">{{ filtered ? t('rolesNoUsersMatch') : t('uxNoUsers') }}</p>
    <div v-else class="table-scroll table-scroll--bounded" tabindex="0" role="region" :aria-label="t('navUsers')">
      <table class="table table--compact table--middle">
        <caption class="sr-only">{{ t('navUsers') }}</caption>
        <thead>
          <tr>
            <th scope="col">{{ t('colUser') }}</th>
            <th scope="col">{{ t('colStatus') }}</th>
            <th scope="col" class="fold-away">{{ t('rolesColRoles') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="u in users" :key="u.id">
            <td>
              <RouterLink class="user-link" :to="{ name: 'access-user', params: { id: u.id } }">{{ nameOf(u) }}</RouterLink>
              <span class="cell-sub id" :title="api.identityTitleOf(u)">{{ api.identityOf(u) }}</span>
              <span v-if="u.roles?.length" class="cell-sub cell-sub--folded">
                <span class="role-tags"><span v-for="r in u.roles" :key="r" class="tag">{{ r }}</span></span>
              </span>
            </td>
            <td><span :class="statusTag(u.status)">{{ statusLabel(u.status) }}</span></td>
            <td class="fold-away">
              <span class="role-tags">
                <span v-for="r in u.roles ?? []" :key="r" class="tag" :class="{ 'tag--brass': r === 'admin' }">{{ r }}</span>
              </span>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <LoadMore :cursor="paged.cursor.value" :loading="paged.loadingMore.value" :disabled="refreshing" @more="paged.loadMore()" />
  </template>
</template>

<style scoped>
.create {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(12rem, 1fr));
  gap: var(--space-3);
  margin-bottom: var(--space-4);
  align-items: end;
}

.create__check {
  align-self: center;
}

.create__actions {
  display: flex;
  gap: var(--space-2);
  align-items: center;
}

.user-link {
  font-weight: 600;
}

.role-tags {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1);
}
</style>
