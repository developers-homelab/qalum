<script setup lang="ts">
// RemoteAccess is the administrator's list of every paired device (RM-063),
// filterable by when it was last seen so old ones can be cleared out. The
// Remote setting -- the system default and each account's own value -- is on
// the settings page's Remote policy (DESIGN.qalum-settings.md).
import { computed, onMounted, ref } from 'vue'
import * as api from '../api'
import type { AdminRemoteDevice } from '../api'
import InfoNote from '../components/InfoNote.vue'
import LoadMore from '../components/LoadMore.vue'
import Notice from '../components/Notice.vue'
import PageHeader from '../components/PageHeader.vue'
import { ask } from '../confirm'
import { stamp } from '../format'
import { msg, t } from '../i18n'
import type { Deferred, Messages } from '../i18n'
import { usePagedList } from '../paging'
import { requestError, useRequestState } from '../requestState'

const devices = ref<AdminRemoteDevice[]>([])
// One change at a time: a device id.
const busy = ref<string | null>(null)
const notice = ref<Deferred | string>('')
const noticeKind = ref<'ok' | 'error'>('ok')

const devicesState = useRequestState()
const reading = computed(() => devicesState.refreshing.value)

// The filter as typed, and as last applied: "load more" continues the list
// that is shown, not the one being typed.
const seenBefore = ref('')
const appliedSeenBefore = ref<string | undefined>(undefined)
const badTime = ref(false)
const devicesList = usePagedList(devices, devicesState.run, async (cursor) => {
  const body = await api.adminRemoteDevices(appliedSeenBefore.value, { cursor })
  return { items: body.devices, next: body.next_cursor }
}, (d) => d.id)

function report(message: Deferred | string, kind: 'ok' | 'error' = 'ok') {
  notice.value = message
  noticeKind.value = kind
}

async function loadAll() {
  await devicesList.load()
}

/** rfc3339 turns a datetime-local value -- the viewer's local time -- into
 * the instant the server compares by. */
function rfc3339(local: string): string | undefined | null {
  if (!local) return undefined
  const at = new Date(local)
  return Number.isNaN(at.getTime()) ? null : at.toISOString()
}

async function applyFilter() {
  const at = rfc3339(seenBefore.value)
  badTime.value = at === null
  if (at === null) return
  appliedSeenBefore.value = at
  devicesList.reset()
  await devicesList.load()
}

async function clearFilter() {
  seenBefore.value = ''
  await applyFilter()
}

async function remove(d: AdminRemoteDevice) {
  if (busy.value) return
  const device = d.hostname || d.id
  const owner = d.principal_name || d.principal_id
  busy.value = d.id
  let deleted = false
  try {
    if (!(await ask({ message: msg('remoteDeleteConfirm', { device, owner }), confirmLabel: msg('remoteDelete'), danger: true }))) return
    await api.deleteRemoteDevice(d.id)
    devices.value = devices.value.filter((item) => item.id !== d.id)
    report(msg('remoteDeleted', { device }))
    deleted = true
  } catch (e) {
    report(requestError(e), 'error')
  } finally {
    busy.value = null
  }
  if (deleted) await devicesList.load()
}

const statusKeys: Record<string, keyof Messages> = {
  pending: 'remoteStatusPending',
  active: 'remoteStatusActive',
  revoked: 'remoteStatusRevoked',
  expired: 'remoteStatusExpired',
}
const statusText = (status: string) => (statusKeys[status] ? t(statusKeys[status]) : status)

onMounted(() => void loadAll())
</script>

<template>
  <PageHeader :title="t('remoteAdminTitle')" :sub="t('remoteAdminIntro')">
    <template #actions><button :disabled="reading || !!busy" @click="loadAll">{{ t('refresh') }}</button></template>
  </PageHeader>

  <Notice :message="notice" :kind="noticeKind" @dismiss="notice = ''" />
  <InfoNote tone="quiet">
    {{ t('remotePolicyMoved') }}
    <RouterLink :to="{ name: 'settings', params: { scope: 'system', page: 'remote' } }">{{ t('settingsPage_remote') }}</RouterLink>
  </InfoNote>

  <div class="sections">
    <section aria-labelledby="h-remote-devices">
      <h2 id="h-remote-devices">{{ t('remoteDevicesTitle') }}</h2>
      <form class="toolbar filters" :aria-label="t('remoteFilterLabel')" @submit.prevent="applyFilter">
        <div class="field">
          <label class="field-label" for="remote-seen-before">{{ t('remoteSeenBefore') }}</label>
          <input id="remote-seen-before" v-model="seenBefore" type="datetime-local" step="1" />
        </div>
        <div class="actions">
          <button class="primary" type="submit" :disabled="reading">{{ t('remoteFilterApply') }}</button>
          <button type="button" :disabled="reading" @click="clearFilter">{{ t('remoteFilterClear') }}</button>
        </div>
      </form>
      <p v-if="badTime" class="field-error" role="alert">{{ t('remoteBadTime') }}</p>
      <Notice :message="devicesState.error.value" kind="error" :retry="devicesState.failed.value && !devicesState.refreshing.value"
        @dismiss="devicesState.error.value = ''" @retry="devicesList.load" />
      <p v-if="devicesState.stale.value" class="muted text-sm" role="status">{{ t('uxStale') }}</p>
      <p v-if="devicesState.loading.value" class="empty">{{ t('loading') }}</p>
      <template v-else-if="devicesState.loaded.value">
        <p v-if="!devices.length" class="empty">{{ t('remoteDevicesNone') }}</p>
        <div v-else class="table-scroll table-scroll--bounded" tabindex="0" role="region" :aria-label="t('remoteDevicesTitle')">
          <table class="table table--middle">
            <caption class="sr-only">{{ t('remoteDevicesTitle') }}</caption>
            <thead>
              <tr>
                <th scope="col">{{ t('remoteColOwner') }}</th>
                <th scope="col">{{ t('remoteColDevice') }}</th>
                <th scope="col">{{ t('remoteColStatus') }}</th>
                <th scope="col">{{ t('remoteColOnline') }}</th>
                <th scope="col">{{ t('remoteColLastSeen') }}</th>
                <th scope="col"><span class="sr-only">{{ t('colActionsLabel') }}</span></th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="d in devices" :key="d.id" :class="{ 'is-revoked': d.status === 'revoked' }">
                <td>{{ d.principal_name || d.principal_id }}</td>
                <td>
                  <strong :id="`remote-admin-${d.id}`">{{ d.hostname || d.id }}</strong>
                  <code class="cell-sub id">{{ d.id }}</code>
                </td>
                <td><span class="tag" :class="{ 'tag--ok': d.status === 'active', 'tag--warn': d.status === 'revoked' }">{{ statusText(d.status) }}</span></td>
                <td>
                  <span class="tag" :class="{ 'tag--ok': d.online }">{{ d.online ? t('remoteOnline') : t('remoteOffline') }}</span>
                </td>
                <td class="nowrap">{{ d.last_seen_at ? stamp(d.last_seen_at) : t('never') }}</td>
                <td>
                  <div class="actions">
                    <button
                      class="danger"
                      :disabled="!!busy || reading"
                      :aria-busy="busy === d.id"
                      :aria-describedby="`remote-admin-${d.id}`"
                      @click="remove(d)"
                    >{{ busy === d.id ? t('uxWorking') : t('remoteDelete') }}</button>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <LoadMore :cursor="devicesList.cursor.value" :loading="devicesList.loadingMore.value" :disabled="reading || !!busy" @more="devicesList.loadMore" />
      </template>
    </section>
  </div>
</template>

<style scoped>
.sections {
  display: flex;
  flex-direction: column;
  gap: var(--space-7);
}

.sections h2 {
  margin-bottom: var(--space-1);
}

.sections .muted {
  margin-bottom: var(--space-3);
}

.filters {
  align-items: flex-end;
}

.nowrap {
  white-space: nowrap;
}

.actions button {
  white-space: nowrap;
}
</style>
