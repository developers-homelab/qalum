<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import * as api from '../api'
import type { Connection } from '../api'
import ConnectionTable from '../components/ConnectionTable.vue'
import LiveStatus from '../components/LiveStatus.vue'
import LoadMore from '../components/LoadMore.vue'
import Notice from '../components/Notice.vue'
import PageHeader from '../components/PageHeader.vue'
import { ask } from '../confirm'
import { reportLiveCount } from '../daylight'
import { msg, t } from '../i18n'
import type { Deferred } from '../i18n'
import { appendPage, readPages } from '../paging'
import { confirmedAt, useLive } from '../live'
import { requestError, useRequestState } from '../requestState'
import { can } from '../session'

const connections = ref<Connection[]>([])
const closedIds = new Set<string>()
const node = ref('')
const busy = ref(new Set<string>())
const seenAt = ref(0)
const notice = ref<Deferred | string>('')
const noticeKind = ref<'ok' | 'error'>('ok')
const { loading, refreshing, loaded, failed, stale, error, run } = useRequestState()
// What the table is current as of: when it was read, or when the stream last
// said nothing has changed since (CN-075).
const currentAt = computed(() => Math.max(seenAt.value, confirmedAt.value))
const age = computed(() => seenAt.value ? Math.max(0, (currentAt.value - seenAt.value) / 1000) : 0)
// CN-042: the live list pages too. A poll reads as many pages as are shown, so
// a page brought in with "load more" stays live instead of being dropped at
// the next tick; the count is the server's total, not this page's length.
const cursor = ref('')
const pages = ref(1)
const total = ref(0)
const loadingMore = ref(false)
const key = (item: Connection) => item.session_id
async function readPage(cursor: string) {
  const body = await api.myConnections({ cursor })
  node.value = body.node
  total.value = body.total
  return { items: body.connections.filter((item) => !closedIds.has(item.session_id)), next: body.next_cursor }
}

async function refresh(afterWrite = false) {
  if ((busy.value.size && !afterWrite) || loadingMore.value) return
  await run(async () => {
    const page = await readPages(readPage, pages.value, key)
    connections.value = page.items
    cursor.value = page.next
    seenAt.value = Date.now()
    reportLiveCount(total.value)
  })
}

async function loadMore() {
  if (!cursor.value || loadingMore.value || refreshing.value) return
  loadingMore.value = true
  try {
    await run(async () => {
      const page = await readPage(cursor.value)
      connections.value = appendPage(connections.value, page.items, key)
      cursor.value = page.next
      pages.value++
    })
  } finally {
    loadingMore.value = false
  }
}

async function closeConnection(conn: Connection) {
  if (refreshing.value || busy.value.has(conn.session_id) || !can('tunnels:close')) return
  const host = conn.public_host || conn.prefix
  busy.value.add(conn.session_id)
  try {
    if (!(await ask({ message: msg('closeConfirm', { host }), context: [{ label: t('colDevice'), value: conn.credential_label || conn.credential_id }, { label: t('colAddress'), value: conn.client_address || '-' }, { label: t('uiNode', { node: node.value }), value: host }], confirmLabel: msg('close'), danger: true }))) return
    await api.closeMyConnection(conn.session_id)
    closedIds.add(conn.session_id)
    connections.value = connections.value.filter((item) => !closedIds.has(item.session_id))
    notice.value = msg('closed', { host })
    noticeKind.value = 'ok'
    await refresh(true)
  } catch (e) {
    notice.value = requestError(e)
    noticeKind.value = 'error'
  } finally {
    busy.value.delete(conn.session_id)
  }
}

onMounted(() => void refresh())
useLive(['connections'], () => void refresh())
</script>

<template>
  <PageHeader :title="t('navMine')" :sub="node ? t('liveOnNode', { node }) : ''">
    <template #actions>
      <button :disabled="refreshing || busy.size > 0" @click="refresh()">{{ t('refresh') }}</button>
      <RouterLink class="btn-link" to="/credentials">{{ t('myDeviceKeys') }}</RouterLink>
    </template>
  </PageHeader>

  <Notice :message="notice" :kind="noticeKind" @dismiss="notice = ''" />
  <Notice :message="error" kind="error" :retry="failed && !refreshing" @dismiss="error = ''" @retry="refresh()" />
  <p v-if="stale" class="muted text-sm" role="status">{{ t('uxStale') }}</p>

  <p v-if="loading" class="empty">{{ t('loading') }}</p>
  <!-- Nothing below renders when the load failed: an empty list beside an
       error reads as an answer, and there is none. -->
  <template v-else-if="loaded">
    <ConnectionTable :connections="connections" :age="age" :busy="busy" :disabled="refreshing" :has-more="!!cursor" @close="closeConnection"><template #status><LiveStatus :count="total" :at="currentAt" :busy="connections.length > 0" /></template></ConnectionTable>
    <LoadMore :cursor="cursor" :loading="loadingMore" :disabled="refreshing || busy.size > 0" @more="loadMore" />
  </template>
</template>

<style scoped>
.btn-link {
  color: var(--c-accent);
  text-decoration: none;
  font-size: var(--text-sm);
}

.btn-link:hover {
  text-decoration: underline;
}
</style>
