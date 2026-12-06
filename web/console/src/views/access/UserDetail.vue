<script setup lang="ts">
// One account's page: what it is, what it may do and what it holds. Each
// action asks for its own permission (AUTH-072), so the page shows only what
// the reader can change.
//
// It joins what were two panels: the users page's detail, which opened below
// the table however long the list had grown, and the role assignment panel
// of 角色與權限.
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import * as api from '../../api'
import type { ApiKey, DeviceKey, GrantInfo, PermissionDef, Role, UserDetail } from '../../api'
import ApiKeyTable from '../../components/ApiKeyTable.vue'
import AppIcon from '../../components/AppIcon.vue'
import DeviceTable from '../../components/DeviceTable.vue'
import InfoNote from '../../components/InfoNote.vue'
import LoadMore from '../../components/LoadMore.vue'
import Notice from '../../components/Notice.vue'
import UserAvatar from '../../components/UserAvatar.vue'
import { ask } from '../../confirm'
import { familyChanges } from '../../grants'
import { msg, t } from '../../i18n'
import type { Deferred } from '../../i18n'
import { appendPage, readPages } from '../../paging'
import { groupName, permissionName, roleDescription, roleName } from '../../permissionText'
import { hasPermission, requestError, useRequestState } from '../../requestState'
import { load as loadSession, onSessionLost, principal as self } from '../../session'
import { nameOf, statusLabel, statusTag } from './shared'

const props = defineProps<{ id: string; roles: Role[]; permissions: PermissionDef[] }>()
const emit = defineEmits<{ changed: [] }>()
const router = useRouter()

const may = {
  write: hasPermission('users:write'),
  suspend: hasPermission('users:suspend'),
  remove: hasPermission('users:delete'),
  approve: hasPermission('users:approve'),
  assign: hasPermission('roles:assign'),
  grant: hasPermission('users.permissions:write'),
  changes: hasPermission('audit:read'),
  readDevices: hasPermission('devicekeys:read.any'),
  readApiKeys: hasPermission('apikeys:read.any'),
}

const detail = ref<UserDetail | null>(null)
const missing = ref(false)
const { loading, refreshing, loaded, failed, stale, error, run } = useRequestState()
const user = computed(() => detail.value?.principal ?? null)
const isSelf = computed(() => !!user.value && self.value?.id === user.value.id)
const pending = computed(() => user.value?.status === 'pending_approval')
const heading = ref<HTMLElement | null>(null)

const busy = ref<string | null>(null)
const notice = ref<Deferred | string>('')
const noticeKind = ref<'ok' | 'error'>('ok')
function report(message: Deferred | string, kind: 'ok' | 'error' = 'ok') {
  notice.value = message
  noticeKind.value = kind
}

async function load() {
  missing.value = false
  await run(async () => {
    try {
      detail.value = await api.showUser(props.id)
    } catch (e) {
      if (e instanceof api.ApiError && e.status === 404) {
        missing.value = true
        detail.value = null
        return
      }
      throw e
    }
  })
}

// --- keys (AUTH-001), each read on its own so a failure of one leaves the other ---
const devices = ref<DeviceKey[]>([])
const devicesCursor = ref('')
const devicesPages = ref(1)
const devicesMore = ref(false)
const devicesState = useRequestState()
const apiKeys = ref<ApiKey[]>([])
const apiKeysCursor = ref('')
const apiKeysPages = ref(1)
const apiKeysMore = ref(false)
const apiKeysState = useRequestState()

const devicePage = async (cursor: string) => {
  const body = await api.userDeviceKeys(props.id, { cursor })
  return { items: body.device_keys, next: body.next_cursor }
}
const apiKeyPage = async (cursor: string) => {
  const body = await api.userApiKeys(props.id, { cursor })
  return { items: body.api_keys, next: body.next_cursor }
}
async function loadDevices() {
  if (!may.readDevices) return
  await devicesState.run(async () => {
    const page = await readPages(devicePage, devicesPages.value, (k) => k.id)
    devices.value = page.items
    devicesCursor.value = page.next
  })
}
async function moreDevices() {
  if (!devicesCursor.value || devicesMore.value) return
  devicesMore.value = true
  try {
    await devicesState.run(async () => {
      const page = await devicePage(devicesCursor.value)
      devices.value = appendPage(devices.value, page.items, (k) => k.id)
      devicesCursor.value = page.next
      devicesPages.value++
    })
  } finally { devicesMore.value = false }
}
async function loadApiKeys() {
  if (!may.readApiKeys) return
  await apiKeysState.run(async () => {
    const page = await readPages(apiKeyPage, apiKeysPages.value, (k) => k.id)
    apiKeys.value = page.items
    apiKeysCursor.value = page.next
  })
}
async function moreApiKeys() {
  if (!apiKeysCursor.value || apiKeysMore.value) return
  apiKeysMore.value = true
  try {
    await apiKeysState.run(async () => {
      const page = await apiKeyPage(apiKeysCursor.value)
      apiKeys.value = appendPage(apiKeys.value, page.items, (k) => k.id)
      apiKeysCursor.value = page.next
      apiKeysPages.value++
    })
  } finally { apiKeysMore.value = false }
}

async function refreshAll() {
  await Promise.all([load(), loadDevices(), loadApiKeys(), loadGrants()])
}

// --- status ---
async function suspend() {
  const u = user.value
  if (!u || busy.value || !may.suspend) return
  if (!(await ask({ message: msg('suspendConfirm', { name: nameOf(u) }), confirmLabel: msg('suspend'), danger: true }))) return
  busy.value = 'status'
  try {
    const body = await api.suspendUser(u.id)
    report(msg('suspended', { name: nameOf(u), count: body.closed_tunnels }))
    if (isSelf.value) { onSessionLost(); return }
    await refreshAll()
  } catch (e) { report(requestError(e), 'error') }
  finally { busy.value = null }
}
async function resume() {
  const u = user.value
  if (!u || busy.value || !may.suspend) return
  busy.value = 'status'
  try {
    await api.resumeUser(u.id)
    report(msg('resumed', { name: nameOf(u) }))
    await refreshAll()
  } catch (e) { report(requestError(e), 'error') }
  finally { busy.value = null }
}
async function remove() {
  const u = user.value
  if (!u || busy.value || !may.remove || isSelf.value) return
  if (!(await ask({ message: msg('deleteConfirm', { name: nameOf(u) }), confirmLabel: msg('deleteUser'), danger: true }))) return
  busy.value = 'delete'
  try {
    await api.deleteUser(u.id)
    emit('changed')
    await router.push({ name: 'access-users' })
  } catch (e) { report(requestError(e), 'error') }
  finally { busy.value = null }
}
// Without roles:assign, users:write still makes and unmakes administrators
// (the is_admin flag). With it, the role list below says the same, and two
// controls for one thing would disagree mid-change.
async function setAdmin(isAdmin: boolean) {
  const u = user.value
  if (!u || busy.value || !may.write) return
  busy.value = 'admin'
  try {
    await api.patchUser(u.id, { is_admin: isAdmin })
    if (isSelf.value) await loadSession()
    await refreshAll()
  } catch (e) { report(requestError(e), 'error') }
  finally { busy.value = null }
}

// --- edit (users:write) ---
const editing = ref(false)
const editName = ref('')
const editPassword = ref('')
const editPasswordAgain = ref('')
const editError = ref<Deferred | string>('')
function openEdit() {
  if (!user.value) return
  editName.value = user.value.display_name
  editPassword.value = ''
  editPasswordAgain.value = ''
  editError.value = ''
  editing.value = true
}
function closeEdit() {
  editing.value = false
  editPassword.value = ''
  editPasswordAgain.value = ''
  editError.value = ''
}
async function rename() {
  const u = user.value
  const wanted = editName.value.trim()
  if (!u || busy.value || !may.write || !wanted) return
  busy.value = 'rename'
  editError.value = ''
  try {
    const body = await api.patchUser(u.id, { display_name: wanted })
    if (detail.value) detail.value.principal = body.principal
    editName.value = body.principal.display_name
    if (isSelf.value) await loadSession()
    report(msg('userRenamed', { name: body.principal.display_name }))
  } catch (e) { editError.value = requestError(e) }
  finally { busy.value = null }
}
async function setPassword() {
  const u = user.value
  if (!u || busy.value || !may.write) return
  editError.value = ''
  if (editPassword.value !== editPasswordAgain.value) {
    editError.value = msg('accountPasswordMismatch')
    return
  }
  if (!(await ask({ message: msg('userSetPasswordConfirm', { name: nameOf(u) }), confirmLabel: msg('userSetPassword'), danger: true }))) return
  busy.value = 'password'
  try {
    const body = await api.setUserPassword(u.id, editPassword.value)
    editPassword.value = ''
    editPasswordAgain.value = ''
    report(msg('userPasswordSet', { name: nameOf(u), count: body.revoked_sessions }))
    await load()
  } catch (e) { editError.value = requestError(e) }
  finally { busy.value = null }
}

// --- keys ---
async function revokeKey(
  key: DeviceKey | ApiKey,
  permission: 'devicekeys:revoke.any' | 'apikeys:revoke.any',
  revoke: (userID: string, keyID: string) => Promise<unknown>,
) {
  const u = user.value
  if (!u || busy.value || !hasPermission(permission)) return
  const label = key.label || ('hostname' in key && key.hostname) || key.id
  if (!(await ask({ message: msg('confirmRevokeKey', { label }), confirmLabel: msg('revoke'), danger: true }))) return
  busy.value = key.id
  try {
    await revoke(u.id, key.id)
    report(msg('revoked', { label }))
    await refreshAll()
  } catch (e) { report(requestError(e), 'error') }
  finally { busy.value = null }
}
const revokeDevice = (key: DeviceKey) => revokeKey(key, 'devicekeys:revoke.any', api.revokeUserDeviceKey)
const revokeApiKey = (key: ApiKey) => revokeKey(key, 'apikeys:revoke.any', api.revokeUserApiKey)

// --- roles (roles:assign) ---
const held = computed(() => new Set(user.value?.roles ?? []))

/** toggleRole assigns or removes one role. The box shows what the server
 * holds: it goes back at once, and only the server's answer moves it. One
 * change at a time, so two cannot race past the last-administrator check. */
async function toggleRole(role: string, event: Event) {
  const box = event.target as HTMLInputElement
  const u = user.value
  const has = held.value.has(role)
  box.checked = has
  if (!u || busy.value || !may.assign) return
  busy.value = 'roles'
  try {
    const res = has ? await api.revokeRole(u.id, role) : await api.grantRole(u.id, role)
    u.roles = res.roles
    report(msg(has ? 'roleRevoked' : 'roleGranted', { role: roleName(role), name: nameOf(u) }))
    if (isSelf.value) await loadSession()
    emit('changed')
    await loadGrants()
  } catch (e) { report(requestError(e), 'error') }
  finally { busy.value = null }
}

// --- permissions granted to the account itself (users.permissions:write) ---
const grants = ref<GrantInfo[] | null>(null)
async function loadGrants() {
  if (!may.grant) return
  try {
    grants.value = (await api.getGrants('user', props.id)).permissions
  } catch (e) { report(requestError(e), 'error') }
}
const direct = (g: GrantInfo) => g.granted_by.some((b) => b.provider === 'user')
const viaRoles = (g: GrantInfo) => g.granted_by.filter((b) => b.provider === 'role').map((b) => roleName(b.key)).join('、')

async function toggleDirect(g: GrantInfo, event: Event) {
  const box = event.target as HTMLInputElement
  const u = user.value
  box.checked = direct(g)
  if (!u || !may.grant || !g.editable || busy.value) return
  const list = grants.value ?? []
  const holdsDirect = (name: string) => list.some((x) => x.name === name && direct(x))
  busy.value = 'grants'
  try {
    grants.value = (await api.setGrants('user', u.id, familyChanges(props.permissions, holdsDirect, g.name, !direct(g)))).permissions
    report(msg(direct(g) ? 'grantsRevoked' : 'grantsGranted', { permission: permissionName(g.name), name: nameOf(u) }))
    if (isSelf.value) await loadSession()
  } catch (e) { report(requestError(e), 'error') }
  finally { busy.value = null }
}

// What the account may do: the union of its roles' permissions and of what is
// granted to it directly.
const effective = computed(() => {
  const codes = new Set<string>()
  for (const r of props.roles) if (held.value.has(r.name)) for (const p of r.permissions) codes.add(p)
  for (const g of grants.value ?? []) if (direct(g)) codes.add(g.name)
  return codes
})
const effectiveByGroup = computed(() => {
  const counts = new Map<string, number>()
  for (const def of props.permissions) {
    if (effective.value.has(def.name)) counts.set(def.group, (counts.get(def.group) ?? 0) + 1)
  }
  return [...counts.entries()]
})
const heldNames = computed(() => (user.value?.roles ?? []).map(roleName).join('、'))

// --- back to the list, as it was left ---
const backTo = computed(() => {
  const back = typeof window.history.state?.back === 'string' ? window.history.state.back as string : ''
  return back.startsWith('/access/users') && !back.startsWith('/access/users/') ? back : { name: 'access-users' }
})

watch(() => props.id, async () => {
  closeEdit()
  devicesPages.value = 1
  apiKeysPages.value = 1
  grants.value = null
  await refreshAll()
})
onMounted(async () => {
  await refreshAll()
  await nextTick()
  heading.value?.focus()
})
</script>

<template>
  <RouterLink class="back" :to="backTo"><AppIcon name="arrow" :size="16" class="back__icon" />{{ t('accessBackToUsers') }}</RouterLink>

  <Notice :message="notice" :kind="noticeKind" @dismiss="notice = ''" />
  <Notice :message="error" kind="error" :retry="failed && !refreshing" @dismiss="error = ''" @retry="load()" />
  <p v-if="stale" class="muted text-sm" role="status">{{ t('uxStale') }}</p>
  <p v-if="loading" class="empty">{{ t('loading') }}</p>
  <p v-else-if="missing" class="empty">{{ t('accessUserGone') }}</p>

  <div v-else-if="loaded && user && detail" id="user-detail">
    <div class="who">
      <UserAvatar :name="nameOf(user)" />
      <div class="who__text">
        <h2 id="user-title" ref="heading" tabindex="-1">{{ nameOf(user) }}</h2>
        <span class="muted text-sm id" :title="api.identityTitleOf(user)">{{ api.identityOf(user) }}</span>
      </div>
      <span :class="statusTag(user.status)">{{ statusLabel(user.status) }}</span>
      <div class="actions who__actions">
        <button v-if="may.write" type="button" :disabled="!!busy" :aria-expanded="editing" aria-controls="user-edit"
          @click="editing ? closeEdit() : openEdit()">{{ editing ? t('userEditClose') : t('userEdit') }}</button>
        <template v-if="may.write && !may.assign && !pending">
          <button v-if="!api.isAdmin(user)" type="button" :disabled="!!busy" @click="setAdmin(true)">{{ t('promote') }}</button>
          <button v-else type="button" :disabled="!!busy" @click="setAdmin(false)">{{ t('demote') }}</button>
        </template>
        <template v-if="may.suspend && !pending">
          <button v-if="user.status === 'active'" type="button" :disabled="!!busy" @click="suspend">{{ t('suspend') }}</button>
          <button v-else type="button" :disabled="!!busy" @click="resume">{{ t('resume') }}</button>
        </template>
        <button v-if="may.remove" type="button" class="danger" :disabled="!!busy || isSelf" @click="remove">{{ t('deleteUser') }}</button>
      </div>
    </div>

    <InfoNote v-if="pending" :title="t('rolesStatusPending')">
      {{ t('accessUserPending') }}
      <RouterLink v-if="may.approve" :to="{ name: 'access-pending' }">{{ t('navPending') }}</RouterLink>
    </InfoNote>

    <div v-if="editing && may.write" id="user-edit" class="edit panel" role="group"
      :aria-label="t('userEditTitle', { name: nameOf(user) })">
      <Notice :message="editError" kind="error" @dismiss="editError = ''" />
      <form class="edit__row" @submit.prevent="rename">
        <label class="field">
          <span>{{ t('displayName') }}</span>
          <input v-model="editName" type="text" maxlength="128" required />
        </label>
        <button class="primary" type="submit"
          :disabled="!!busy || !editName.trim() || editName.trim() === user.display_name"
          :aria-busy="busy === 'rename'">{{ busy === 'rename' ? t('saving') : t('save') }}</button>
      </form>
      <form v-if="user.issuer === 'local'" class="edit__password" @submit.prevent="setPassword">
        <h3>{{ t('userSetPassword') }}</h3>
        <p class="muted text-sm">{{ t('userSetPasswordIntro') }}</p>
        <div class="edit__row">
          <label class="field">
            <span id="edit-password-label">{{ t('accountNewPassword') }}</span>
            <input v-model="editPassword" aria-labelledby="edit-password-label" type="password" autocomplete="new-password" required minlength="8" maxlength="256" aria-describedby="edit-password-rule" />
            <small id="edit-password-rule" class="muted">{{ t('passwordRule') }}</small>
          </label>
          <label class="field">
            <span>{{ t('accountConfirmPassword') }}</span>
            <input v-model="editPasswordAgain" type="password" autocomplete="new-password" required minlength="8" maxlength="256" />
          </label>
          <button class="danger" type="submit" :disabled="!!busy || !editPassword || !editPasswordAgain"
            :aria-busy="busy === 'password'">{{ busy === 'password' ? t('saving') : t('userSetPassword') }}</button>
        </div>
      </form>
      <p v-else class="muted text-sm">{{ t('userNoPassword') }}</p>
    </div>

    <dl class="counts">
      <div><dt>{{ t('liveTunnels') }}</dt><dd>{{ detail.live_connections }}</dd></div>
      <div><dt>{{ t('deviceCount') }}</dt><dd>{{ detail.devices }} ({{ detail.revoked_devices }} {{ t('revokedCount') }})</dd></div>
      <div><dt>{{ t('apiKeyCount') }}</dt><dd>{{ detail.api_keys }} ({{ detail.revoked_api_keys }} {{ t('revokedCount') }})</dd></div>
      <div><dt>{{ t('sessionCount') }}</dt><dd>{{ detail.sessions }}</dd></div>
    </dl>

    <div class="grid">
      <section class="block" aria-labelledby="user-roles-title">
        <h3 id="user-roles-title">{{ t('rolesAssignedRoles') }}</h3>
        <template v-if="may.assign">
          <p class="muted text-sm">{{ t('rolesAssignHint') }}</p>
          <fieldset class="role-choices" aria-labelledby="user-roles-title">
            <label v-for="r in roles" :key="r.name" class="role-choice" :class="{ 'is-held': held.has(r.name) }">
              <input type="checkbox" :checked="held.has(r.name)" :disabled="!!busy"
                :aria-label="`${r.name} — ${nameOf(user)}`" @change="toggleRole(r.name, $event)" />
              <span class="role-choice__text">
                <span class="role-choice__head">
                  <strong>{{ roleName(r.name) }}</strong>
                  <code class="tag tag--code">{{ r.name }}</code>
                  <span v-if="r.builtin" class="tag tag--accent">{{ t('roleBuiltin') }}</span>
                </span>
                <span class="muted text-sm">{{ roleDescription(r.name, r.description) }}</span>
              </span>
            </label>
          </fieldset>
          <p class="muted text-sm">{{ t('rolesImmediateBody') }} {{ t('rolesLastAdminNote') }}</p>
        </template>
        <p v-else-if="user.roles?.length" class="role-tags">
          <span v-for="r in user.roles" :key="r" class="tag">{{ r }}</span>
        </p>
        <p v-else class="muted text-sm">{{ t('rolesEffectiveNone') }}</p>
      </section>

      <section v-if="may.assign" class="block" aria-labelledby="user-effective-title">
        <h3 id="user-effective-title">{{ t('rolesEffective') }} <span class="count">{{ effective.size }}</span></h3>
        <p class="muted text-sm">{{ heldNames ? t('rolesEffectiveFrom', { roles: heldNames }) : t('rolesEffectiveNone') }}</p>
        <ul class="group-counts">
          <li v-for="[group, count] in effectiveByGroup" :key="group" class="tag">{{ groupName(group) }} {{ count }}</li>
        </ul>
        <p class="links">
          <RouterLink :to="{ name: 'access-permissions' }">{{ t('rolesViewAll') }}</RouterLink>
          <RouterLink v-if="may.changes" :to="{ name: 'access-changes', query: { user: user.id } }">{{ t('rolesViewChanges') }}</RouterLink>
        </p>
      </section>
    </div>

    <section v-if="may.grant && grants" class="block" aria-labelledby="user-grants-title">
      <h3 id="user-grants-title">{{ t('grantsDirectTitle') }}</h3>
      <p class="muted text-sm">{{ t('grantsDirectHint') }}</p>
      <fieldset class="direct" aria-labelledby="user-grants-title">
        <label v-for="g in grants" :key="g.name" class="direct__item" :class="{ 'is-held': g.granted }">
          <input type="checkbox" :checked="direct(g)" :disabled="!g.editable || !!busy"
            :aria-label="t('grantsToggleFor', { permission: permissionName(g.name), name: nameOf(user) })"
            @change="toggleDirect(g, $event)" />
          <span class="direct__text">
            <span>{{ permissionName(g.name) }} <code class="text-xs">{{ g.name }}</code></span>
            <span v-if="viaRoles(g)" class="muted text-xs">{{ t('grantsViaRoles', { roles: viaRoles(g) }) }}</span>
            <span v-if="!g.editable" class="muted text-xs">{{ t('permsNotHeld') }}</span>
          </span>
        </label>
      </fieldset>
    </section>

    <!-- Not sections: each table is already a region by that name, and a
         second landmark around it with the same name tells a screen reader
         the page has two of them. -->
    <div v-if="may.readDevices" class="block" data-testid="user-device-keys">
      <h3>{{ t('myDeviceKeys') }}</h3>
      <Notice :message="devicesState.error.value" kind="error" :retry="!devicesState.refreshing.value"
        @dismiss="devicesState.error.value = ''" @retry="loadDevices" />
      <p v-if="devicesState.stale.value" class="muted text-sm" role="status">{{ t('uxStale') }}</p>
      <p v-if="devicesState.loading.value" class="empty">{{ t('loading') }}</p>
      <DeviceTable v-else-if="devicesState.loaded.value" :keys="devices" :empty="t('userDeviceKeysNone')" :busy="busy"
        :disabled="!!busy" :readonly="!hasPermission('devicekeys:revoke.any')" @revoke="revokeDevice" />
      <LoadMore v-if="devicesState.loaded.value" :cursor="devicesCursor" :loading="devicesMore" :disabled="!!busy" @more="moreDevices" />
    </div>
    <div v-if="may.readApiKeys" class="block" data-testid="user-api-keys">
      <h3>{{ t('myApiKeys') }}</h3>
      <Notice :message="apiKeysState.error.value" kind="error" :retry="!apiKeysState.refreshing.value"
        @dismiss="apiKeysState.error.value = ''" @retry="loadApiKeys" />
      <p v-if="apiKeysState.stale.value" class="muted text-sm" role="status">{{ t('uxStale') }}</p>
      <p v-if="apiKeysState.loading.value" class="empty">{{ t('loading') }}</p>
      <ApiKeyTable v-else-if="apiKeysState.loaded.value" :keys="apiKeys" :empty="t('userApiKeysNone')" :busy="busy"
        :disabled="!!busy" :readonly="!hasPermission('apikeys:revoke.any')" @revoke="revokeApiKey" />
      <LoadMore v-if="apiKeysState.loaded.value" :cursor="apiKeysCursor" :loading="apiKeysMore" :disabled="!!busy" @more="moreApiKeys" />
    </div>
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

/* The arrow points forward everywhere else; back is the same arrow turned. */
.back__icon {
  transform: scaleX(-1);
}

.who {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-3);
  margin-bottom: var(--space-4);
}

.who__text {
  display: grid;
  min-width: 0;
}

.who__text h2 {
  font-size: var(--text-xl);
}

/* Focus is moved here so a screen reader starts at the account; it is not a
   control, and a ring around it reads as one. */
.who__text h2:focus {
  outline: none;
}

.who__actions {
  margin-left: auto;
}

.edit {
  display: grid;
  gap: var(--space-4);
  margin-bottom: var(--space-4);
}

.edit__row {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-3);
  align-items: end;
}

.edit__row .field {
  flex: 1;
  min-width: 12rem;
  max-width: 20rem;
}

.edit__password h3 {
  margin-bottom: var(--space-1);
}

.edit__password .muted {
  margin-bottom: var(--space-3);
}

.counts {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-5);
  margin: 0 0 var(--space-5);
}

.counts dt {
  color: var(--c-text-muted);
  font-size: var(--text-sm);
}

.counts dd {
  margin: 0;
  font-size: var(--text-lg);
  font-variant-numeric: tabular-nums;
}

/* One column: each part of the account is the page's width, read top to
   bottom, never squeezed beside another. */
.grid {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
}

/* The page's parts are divided by a rule and a heading, not boxed: a table
   in a box in a box was the double frame the roles page had. */
.block {
  display: grid;
  gap: var(--space-2);
  padding-top: var(--space-4);
  margin-top: var(--space-4);
  border-top: 1px solid var(--c-line);
  min-width: 0;
}

.block h3 {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

fieldset {
  margin: 0;
  min-width: 0;
}

.role-choices {
  border: 0;
  padding: 0;
  display: grid;
  gap: var(--space-2);
  grid-template-columns: repeat(auto-fill, minmax(16rem, 1fr));
}

.role-choice {
  display: flex;
  gap: var(--space-3);
  align-items: flex-start;
  padding: var(--space-3);
  border: 1px solid var(--c-line);
  border-radius: var(--radius-2);
  cursor: pointer;
}

.role-choice.is-held {
  border-color: color-mix(in srgb, var(--c-accent) 45%, transparent);
}

.role-choice input {
  margin-top: .2rem;
}

.role-choice__text {
  display: grid;
  gap: var(--space-1);
  min-width: 0;
}

.role-choice__head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
}

.role-tags,
.group-counts {
  list-style: none;
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1) var(--space-2);
}

.links {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-4);
}

.direct {
  display: grid;
  gap: var(--space-1);
  grid-template-columns: repeat(auto-fill, minmax(18rem, 1fr));
  max-height: 24rem;
  overflow: auto;
  padding: var(--space-2);
  border: 1px solid var(--c-line);
  border-radius: var(--radius-2);
}

.direct__item {
  display: flex;
  gap: var(--space-2);
  align-items: flex-start;
  padding: var(--space-1) var(--space-2);
  border-radius: var(--radius-2);
}

.direct__item.is-held {
  background: var(--c-surface-sunken);
}

.direct__text {
  display: grid;
  min-width: 0;
  overflow-wrap: anywhere;
}

</style>
