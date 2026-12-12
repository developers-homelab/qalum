<script setup lang="ts">
// Sessions is the history the live view drops (AUD-001..004): what ran, for
// how long, and how it ended.
import { computed, onMounted, ref } from 'vue'
import SearchField from '../components/SearchField.vue'
import TabBar from '../components/TabBar.vue'
import * as api from '../api'
import type { SessionRecord } from '../api'
import LoadMore from '../components/LoadMore.vue'
import Notice from '../components/Notice.vue'
import PageHeader from '../components/PageHeader.vue'
import { bytes, duration, stamp } from '../format'
import { t } from '../i18n'
import { useRequestState } from '../requestState'

const sessions = ref<SessionRecord[]>([])
const cursor = ref('')
const status = ref('all'), search = ref('')
const sessionTabs = computed(() => [{ id: 'all', label: t('uiSessionsAll') }, { id: 'open', label: t('stillOpen') }, { id: 'ended', label: t('uiSessionsEnded') }])
const filteredSessions = computed(() => sessions.value.filter(s => [s.allocated_prefix,s.principal_name,s.principal_id,s.end_reason].join(' ').toLocaleLowerCase().includes(search.value.toLocaleLowerCase().trim())))
const sessionQuery = (filter: string) => filter === 'all' ? {} : { open: filter === 'open' }
async function selectStatus(id: string) { if (refreshing.value || loadingMore.value) return; status.value = id; await load() }
const { loading, refreshing, loaded, failed, stale, error: notice, run } = useRequestState()
const loadingMore = ref(false)
const readFilter = ref('all')

async function load() {
  if (refreshing.value || loadingMore.value) return
  const filter = status.value
  await run(async () => {
    const body = await api.listSessions(sessionQuery(filter))
    sessions.value = body.sessions
    cursor.value = body.next_cursor
    readFilter.value = filter
  })
  // Keep the selected filter truthful when a new query could not be loaded.
  if (failed.value) status.value = readFilter.value
}

async function loadMore() {
  if (!cursor.value || refreshing.value || loadingMore.value) return
  loadingMore.value = true
  try {
    await run(async () => {
      const body = await api.listSessions({ ...sessionQuery(readFilter.value), cursor: cursor.value })
      const known = new Set(sessions.value.map((session) => session.id))
      sessions.value = sessions.value.concat(body.sessions.filter((session) => !known.has(session.id)))
      cursor.value = body.next_cursor
    })
  } finally {
    loadingMore.value = false
  }
}

/** elapsed renders how long a session ran, or how long it has been running. */
function elapsed(s: SessionRecord): string {
  const start = new Date(s.started_at).getTime()
  const end = s.ended_at ? new Date(s.ended_at).getTime() : Date.now()
  if (Number.isNaN(start) || Number.isNaN(end)) return '-'
  return duration((end - start) / 1000)
}

onMounted(load)
</script>

<template>
  <PageHeader :title="t('sessionHistory')"><template #actions><button :disabled="refreshing || loadingMore" @click="load">{{ t('refresh') }}</button><RouterLink :to="{ name: 'connections' }">{{ t('navConnections') }}</RouterLink></template></PageHeader>

  <Notice
    :message="notice"
    kind="error"
    :retry="failed && !refreshing"
    @dismiss="notice = ''"
    @retry="load()"
  />

  <p v-if="stale" class="muted text-sm" role="status">{{ t('uxStale') }}</p>

  <TabBar :tabs="sessionTabs" :active="status" :label="t('sessionHistory')" id-prefix="session-tab" panel="session-panel" @select="selectStatus" />
  <section id="session-panel" role="tabpanel" :aria-labelledby="'session-tab-' + status">
  <div class="toolbar"><SearchField v-model="search" :label="t('uiSessionSearch')" /><span v-if="cursor" class="muted text-sm">{{ t('uiSessionFilterLoaded') }}</span></div>

  <p v-if="loading" class="empty">{{ t('loading') }}</p>
  <!-- "no sessions" is an answer; a failed load has none to give, so this
       branch renders nothing at all rather than an empty element standing in
       for it. -->
  <template v-else-if="loaded">
    <p v-if="!filteredSessions.length" class="empty">{{ t('noSessions') }}</p>

    <div v-else class="table-scroll table-scroll--bounded" tabindex="0" role="region" :aria-label="t('sessionHistory')">
      <table class="table">
        <caption class="sr-only">{{ t('sessionHistory') }}</caption>
        <thead>
          <tr>
            <th scope="col">{{ t('colOwner') }}</th>
            <th scope="col">{{ t('colPrefix') }}</th>
            <th scope="col" class="fold-away">{{ t('colStarted') }}</th>
            <th scope="col" class="fold-away">{{ t('colEnded') }}</th>
            <th scope="col" class="num">{{ t('colUptime') }}</th>
            <th scope="col">{{ t('colReason') }}</th>
            <th scope="col" class="num">{{ t('colRequests') }}</th>
            <th scope="col" class="num">{{ t('colTraffic') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="s in filteredSessions" :key="s.id">
            <td>{{ s.principal_name || s.principal_id }}</td>
            <td>
              <code class="id">{{ s.allocated_prefix || '-' }}</code>
              <span class="cell-sub cell-sub--folded">
                {{ stamp(s.started_at) }}
                <template v-if="s.ended_at"> → {{ stamp(s.ended_at) }}</template>
              </span>
            </td>
            <td class="fold-away">{{ stamp(s.started_at) }}</td>
            <td class="fold-away">
              <span v-if="s.ended_at">{{ stamp(s.ended_at) }}</span>
              <span v-else class="tag tag--ok">{{ t('stillOpen') }}</span>
            </td>
            <td class="num">{{ elapsed(s) }}</td>
            <td>{{ s.end_reason || '-' }}</td>
            <td class="num">{{ s.requests }}</td>
            <td class="num">{{ bytes(s.bytes_in + s.bytes_out) }}</td>
          </tr>
        </tbody>
      </table>
    </div>

    <LoadMore :cursor="cursor" :loading="loadingMore" :disabled="refreshing" @more="loadMore" />
  </template>
  </section>
</template>
