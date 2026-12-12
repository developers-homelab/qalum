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
import { hasPermission, requestError, useRequestState } from '../requestState'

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
  const body = await api.adminConnections({ cursor })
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

async function close(conn: Connection) {
  if (refreshing.value || busy.value.has(conn.session_id) || !hasPermission('tunnels:close.any')) return
  const host = conn.public_host || conn.prefix
  busy.value.add(conn.session_id)
  try {
    if (!(await ask({ message: msg('closeConfirm', { host }), context: [{ label: t('colOwner'), value: conn.principal_name || conn.principal_id }, { label: t('colDevice'), value: conn.credential_label || conn.credential_id }, { label: t('uiNode', { node: node.value }), value: host }], confirmLabel: msg('close'), danger: true }))) return
    await api.closeConnection(conn.session_id)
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
  <PageHeader :title="t('connections')" :sub="node ? t('liveOnNode', { node }) : t('nodeScope')">
    <template #actions><button :disabled="refreshing || busy.size > 0" @click="refresh()">{{ t('refresh') }}</button></template>
  </PageHeader>

  <Notice :message="notice" :kind="noticeKind" @dismiss="notice = ''" />
  <Notice :message="error" kind="error" :retry="failed && !refreshing" @dismiss="error = ''" @retry="refresh()" />
  <p v-if="stale" class="muted text-sm" role="status">{{ t('uxStale') }}</p>

  <p v-if="loading" class="empty">{{ t('loading') }}</p>
  <!-- The table draws its own "nothing here" line, which is an answer this
       page does not have when the load failed. -->
  <template v-else-if="loaded">
    <!-- CN-052: the node this covers is named on the view itself, because the
         registry behind it belongs to one process. -->
    <ConnectionTable :connections="connections" :age="age" show-owner :busy="busy" :disabled="refreshing" :has-more="!!cursor" @close="close"><template #status><LiveStatus :count="total" :at="currentAt" :node="node" :busy="connections.length > 0" /></template></ConnectionTable>
    <LoadMore :cursor="cursor" :loading="loadingMore" :disabled="refreshing || busy.size > 0" @more="loadMore" />
  </template>
</template>
