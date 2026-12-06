<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref } from 'vue'
import * as api from '../api'
import type { Connection } from '../api'
import BurrowScene from '../components/BurrowScene.vue'
import AppIcon from '../components/AppIcon.vue'
import Notice from '../components/Notice.vue'
import TunnelAddress from '../components/TunnelAddress.vue'
import { reportLiveCount } from '../daylight'
import { clock, duration } from '../format'
import { t } from '../i18n'
import type { Deferred } from '../i18n'
import { hasPermission, requestError } from '../requestState'
import { confirmedAt, useLive } from '../live'
import { pendingCount } from './access/shared'

interface Section<T> { data: T | null; failed: boolean; error: Deferred | string; at: number }
const section = <T,>(): Section<T> => ({ data: null, failed: false, error: '', at: 0 })
const live = reactive(section<api.ConnectionsResponse>())
const accounts = reactive(section<number>())
const refreshing = ref(false)
const readAll = hasPermission('tunnels:read.any')
const readLive = readAll || hasPermission('tunnels:read')
const approveAccounts = hasPermission('users:approve')
const connectionRoute = readAll ? 'connections' : 'mine'
const latest = computed<Connection[]>(() => [...(live.data?.connections ?? [])]
  .sort((a, b) => b.started_at.localeCompare(a.started_at) || a.session_id.localeCompare(b.session_id)).slice(0, 3))
const notice = computed(() => live.error || accounts.error)
const anyFailure = computed(() => live.failed || accounts.failed)
const stale = computed(() => (live.failed && live.data !== null) || (accounts.failed && accounts.data !== null))
let active = true
const currentAt = (s: Section<unknown>) => s.failed || !s.at ? s.at : Math.max(s.at, confirmedAt.value)
const liveAge = computed(() => live.at ? Math.max(0, (currentAt(live) - live.at) / 1000) : 0)

async function fill<T>(target: Section<T>, fetcher: () => Promise<T>) {
  try {
    const value = await fetcher()
    if (!active) return
    target.data = value; target.failed = false; target.error = ''; target.at = Date.now()
  } catch (error) {
    if (!active) return
    target.error = requestError(error); target.failed = !!target.error
  }
}
async function refresh() {
  if (refreshing.value) return
  refreshing.value = true
  try {
    await Promise.all([
      readLive ? fill(live, () => readAll ? api.adminConnections() : api.myConnections()) : Promise.resolve(),
      approveAccounts ? fill(accounts, async () => (pendingCount.value = (await api.pendingUsers({ limit: 1 })).total)) : Promise.resolve(),
    ])
    if (active && live.data && !live.failed) reportLiveCount(live.data.total)
  } finally { refreshing.value = false }
}
function dismissError() { live.error = ''; accounts.error = '' }
onMounted(() => { void refresh() })
useLive(['connections', 'pending_users'], () => { void refresh() })
onUnmounted(() => { active = false })
</script>

<template>
  <section class="overview-hero" aria-labelledby="overview-title">
    <BurrowScene variant="overview" />
    <div class="overview-hero__content">
      <div class="overview-heading">
        <h1 id="overview-title">{{ t('navOverview') }}</h1>
        <p>{{ live.data?.node ? t('uiNode', { node: live.data.node }) : t('uiOverviewIntro') }}</p>
      </div>
      <div class="overview-actions">
        <button :disabled="refreshing" @click="refresh"><AppIcon name="refresh" :size="16" />{{ t('refresh') }}</button>
      </div>
    </div>
    <div class="overview-hero__stage-reserve" aria-hidden="true" />
  </section>

  <div class="overview-metrics" data-testid="overview-metrics">
    <RouterLink v-if="readLive" class="metric" :to="{ name: connectionRoute }">
      <div class="metric-top"><span>{{ t('overviewLive') }}</span><AppIcon name="tunnels" /></div>
      <strong>{{ live.data ? live.data.total : '—' }}</strong>
      <span class="metric-note">{{ live.failed ? t('uiUnavailable') : readAll ? t('nodeScope') : t('uiOwnScope') }}</span>
      <span v-if="live.at" class="metric-time">{{ t('updatedAt', { time: clock(currentAt(live)) }) }}</span>
    </RouterLink>
    <RouterLink v-if="approveAccounts" class="metric" :to="{ name: 'access-pending' }">
      <div class="metric-top"><span>{{ t('overviewAccounts') }}</span><AppIcon name="users" /></div>
      <strong>{{ accounts.data !== null ? accounts.data : '—' }}</strong>
      <span v-if="accounts.failed" class="metric-note">{{ t('uiUnavailable') }}</span>
      <span v-if="accounts.at" class="metric-time">{{ t('updatedAt', { time: clock(currentAt(accounts)) }) }}</span>
    </RouterLink>
  </div>
  <Notice :message="notice" kind="error" :retry="anyFailure" @retry="refresh" @dismiss="dismissError" />
  <p v-if="stale" class="overview-stale" role="status">{{ t('uxStale') }}</p>

  <section v-if="readLive" class="overview-section" aria-labelledby="recent-title">
    <header class="section-heading"><h2 id="recent-title">{{ t('uiLatest') }}</h2><span v-if="live.at">{{ t('updatedAt', { time: clock(currentAt(live)) }) }}</span></header>
    <p v-if="!live.data" class="overview-empty">{{ t(live.failed ? 'uiUnavailable' : 'loading') }}</p>
    <div v-else-if="!latest.length" class="overview-empty"><AppIcon name="tunnels" :size="28" /><p>{{ t('noConnections') }}</p><p class="muted">{{ t('uiFirstTunnel') }}</p></div>
    <div v-else class="table-scroll overview-table" role="region" :aria-label="t('uiLatest')" tabindex="0">
      <table class="table table--middle">
        <caption class="sr-only">{{ t('uiLatest') }}</caption>
        <thead><tr><th scope="col">{{ t('colPrefix') }}</th><th v-if="readAll" scope="col">{{ t('colOwner') }}</th><th scope="col">{{ t('colPublicHost') }}</th><th scope="col">{{ t('colState') }}</th><th scope="col">{{ t('colUptime') }}</th></tr></thead>
        <tbody><tr v-for="conn in latest" :key="conn.session_id">
          <td class="overview-prefix">{{ conn.prefix }}</td><td v-if="readAll">{{ conn.principal_name || conn.principal_id }}</td>
          <td><TunnelAddress :host="conn.public_host" :prefix="conn.prefix" /></td>
          <td><span class="connection-state"><span aria-hidden="true"></span>{{ t('uiLive') }}</span></td>
          <td class="overview-uptime">{{ duration(conn.elapsed_seconds + liveAge) }}</td>
        </tr></tbody>
      </table>
    </div>
    <footer class="section-footer"><RouterLink :to="{ name: connectionRoute }">{{ t('uiAllConnections') }}<AppIcon name="arrow" :size="16" /></RouterLink></footer>
  </section>

  <section class="overview-section" aria-labelledby="tasks-title">
    <header class="section-heading"><h2 id="tasks-title">{{ t('uiTasks') }}</h2></header>
    <div class="task-list">
      <RouterLink v-if="approveAccounts && accounts.data" :to="{ name: 'access-pending' }" class="task">
        <span class="task-icon"><AppIcon name="users" /></span><span><strong>{{ t('overviewAccounts') }}</strong><span>{{ accounts.data }} · {{ t('uiReviewAccounts') }}</span></span><AppIcon name="chevron" :size="17" />
      </RouterLink>
      <p v-if="accounts.failed" class="muted task-note">{{ t('uiUnavailable') }}</p>
      <p v-else-if="approveAccounts && accounts.data === null" class="muted task-note">{{ t('loading') }}</p>
      <p v-else-if="!accounts.data" class="muted task-note">{{ t('uiNothingPending') }}</p>
    </div>
  </section>
</template>

<style scoped>
.overview-metrics { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 16rem), 1fr)); gap: .95rem; margin-bottom: 1.15rem; }
.metric { display: flex; flex-direction: column; gap: .35rem; min-width: 0; padding: .95rem 1rem; background: var(--c-surface); border: 1px solid var(--c-line); border-radius: 8px; text-decoration: none; color: var(--c-text); box-shadow: var(--shadow-1); }
.metric:hover { border-color: var(--c-line-strong); color: var(--c-text); }
.metric-top { display: flex; align-items: center; justify-content: space-between; gap: .5rem; color: var(--c-text-muted); font-size: .73rem; }
.metric-top svg { color: var(--c-accent); flex: none; width: 22px; height: 22px; }
.metric strong { font-size: 1.6rem; line-height: 1.2; font-weight: 600; font-variant-numeric: tabular-nums; letter-spacing: -.04em; }
.metric-note { display: flex; align-items: center; justify-content: space-between; gap: .5rem; color: var(--c-text-muted); font-size: .66rem; margin-top: auto; line-height: 1.5; }
.metric-time { width: 100%; color: var(--c-text-muted); font-size: .66rem; }
.overview-section { padding: 1.25rem; background: var(--c-surface); border: 1px solid var(--c-line); border-radius: 10px; box-shadow: var(--shadow-1); margin-bottom: 1rem; min-width: 0; }
.section-heading { display: flex; align-items: center; flex-wrap: wrap; gap: .75rem; margin-bottom: .85rem; }
.section-heading h2 { font-size: 1rem; font-weight: 650; }
.section-heading > span { color: var(--c-text-muted); font-size: .73rem; }
.overview-table { border-color: var(--c-line); border-radius: 8px; }
.overview-table td { padding-block: .85rem; font-size: .82rem; }
.overview-prefix { font-weight: 550; }
.overview-table :deep(code) { white-space: nowrap; color: var(--c-accent); font-size: .78rem; }
.overview-uptime { white-space: nowrap; color: var(--c-text-muted); }
.connection-state { display: inline-flex; align-items: center; gap: .45rem; color: var(--c-ok); white-space: nowrap; font-size: .78rem; }
.connection-state > span { width: 6px; height: 6px; border-radius: 50%; background: currentColor; }
.section-footer { margin-top: 1rem; }
.section-footer a { display: inline-flex; align-items: center; gap: .65rem; min-height: 32px; font-size: .8rem; font-weight: 550; text-decoration: none; }
.section-footer a:hover { text-decoration: underline; }
.overview-empty { display: grid; justify-items: center; gap: .6rem; padding: 2.5rem 1rem; color: var(--c-text-muted); text-align: center; font-size: .85rem; }
.task-list { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 16rem), 1fr)); gap: 1rem; }
.task { display: flex; align-items: center; gap: 1rem; min-width: 0; padding: 1.15rem; border: 1px solid var(--c-line); border-radius: 8px; text-decoration: none; color: var(--c-text); }
.task:hover { border-color: var(--c-line-strong); background: var(--c-surface-raised); }
.task-icon { color: var(--c-accent); flex: none; }
.task > span:nth-child(2) { flex: 1; min-width: 0; }
.task strong { font-size: .82rem; font-weight: 550; display: block; }
.task span span { display: block; font-size: .75rem; color: var(--c-text-muted); margin-top: .35rem; }
.task-note { font-size: .85rem; padding-block: .8rem; }
.overview-stale { margin-bottom: 1rem; font-size: .85rem; color: var(--c-text-muted); }

.overview-hero {
  position: relative;
  isolation: isolate;
  display: grid;
  grid-template-columns: minmax(0, 1fr) 13.5rem;
  align-items: center;
  min-height: 10.25rem;
  margin: 1.25rem 0 1.15rem;
  padding: 1.4rem 1.75rem;
  border: 1px solid var(--c-line);
  border-radius: 16px;
  overflow: hidden;
  box-shadow: var(--shadow-1);
}
.overview-hero__content {
  position: relative;
  z-index: 1;
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  justify-content: center;
  gap: .85rem;
  min-width: 0;
}
.overview-hero__stage-reserve { pointer-events: none; }
.overview-heading h1 { font-weight: 700; font-size: clamp(1.5rem, 2.3vw, 1.85rem); letter-spacing: -.04em; color: var(--c-text-loud); }
.overview-heading p { margin-top: .35rem; font-size: .85rem; color: var(--c-text-muted); }
.overview-actions button {
  min-height: 2.25rem;
  padding: .35rem .9rem;
  font-size: .84rem;
  font-weight: 500;
  border-radius: 8px;
  background: color-mix(in srgb, var(--c-surface) 88%, transparent);
  backdrop-filter: blur(8px);
  border-color: color-mix(in srgb, var(--c-line-strong) 45%, var(--c-line));
  box-shadow: var(--shadow-1);
}
.overview-actions button:hover:not(:disabled) { background: var(--c-surface); border-color: var(--c-line-strong); }
@media (max-width: 63.99rem) {
  .overview-hero { grid-template-columns: minmax(0, 1fr) 10.75rem; min-height: 9.25rem; padding: 1.25rem 1.35rem; }
}
@media (max-width: 44rem) {
  .overview-hero { grid-template-columns: minmax(0, 1fr) 8.25rem; min-height: 8.25rem; margin: 1rem 0 1rem; padding: 1.1rem; }
  .overview-metrics { grid-template-columns: 1fr; gap: .6rem; }
  .metric { display: grid; grid-template-columns: minmax(0, 1fr) auto; padding: .85rem 1rem; }
  .metric-top { font-size: .8rem; justify-content: flex-start; gap: .65rem; }
  .metric-top svg { order: -1; width: 19px; height: 19px; }
  .metric-note, .metric-time { grid-column: 1 / -1; width: auto; font-size: .7rem; }
  .metric strong { font-size: 1.5rem; }
  .overview-section { padding: 1rem; }
  .task { padding: .9rem; gap: .75rem; }
}
</style>
