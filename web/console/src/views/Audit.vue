<script setup lang="ts">
// Audit is the trail an administrator reads (CN-084): newest first, a page at
// a time, filtered the way the export is, and exported from here as JSON
// Lines. Every read of it is itself recorded by the server (AUD-015).
import { onMounted, ref } from 'vue'
import { useRoute } from 'vue-router'
import * as api from '../api'
import type { AuditEvent, AuditQuery } from '../api'
import LoadMore from '../components/LoadMore.vue'
import Notice from '../components/Notice.vue'
import PageHeader from '../components/PageHeader.vue'
import { shortSubject, stamp } from '../format'
import { msg, t } from '../i18n'
import type { Deferred } from '../i18n'
import { usePagedList } from '../paging'
import { hasPermission, requestError, useRequestState } from '../requestState'

const events = ref<AuditEvent[]>([])
// Display names of the accounts the pages so far mention, by id.
const names = ref<Record<string, string>>({})
const route = useRoute()
const form = ref({ since: '', until: '', principal: '', type: '' })
const applied = ref<AuditQuery>({})
const badTime = ref(false)
const notice = ref<Deferred | string>('')
const noticeKind = ref<'ok' | 'error'>('ok')
const exporting = ref(false)
const { loading, refreshing, loaded, failed, stale, error, run } = useRequestState()

const paged = usePagedList(events, run, async (cursor) => {
  const body = await api.listAuditEvents(applied.value, { cursor })
  names.value = { ...names.value, ...body.names }
  return { items: body.events, next: body.next_cursor }
}, (e) => e.id)

/** rfc3339 turns a datetime-local value -- the viewer's local time -- into
 * the instant the server compares by. */
function rfc3339(local: string): string | undefined | null {
  if (!local) return undefined
  const at = new Date(local)
  return Number.isNaN(at.getTime()) ? null : at.toISOString()
}

/** localValue is an RFC3339 instant as a datetime-local value, to the second. */
function localValue(instant: string): string {
  const at = new Date(instant)
  if (Number.isNaN(at.getTime())) return ''
  const p = (n: number) => String(n).padStart(2, '0')
  return `${at.getFullYear()}-${p(at.getMonth() + 1)}-${p(at.getDate())}T${p(at.getHours())}:${p(at.getMinutes())}:${p(at.getSeconds())}`
}

/** fromAddress fills the form from the address, so another page can link to
 * a filtered trail: ?since=&until= are RFC3339, ?principal= an account id,
 * and ?type= may repeat. */
function fromAddress() {
  const q = route.query
  const all = (v: unknown): string[] => (Array.isArray(v) ? v : [v]).filter((x): x is string => typeof x === 'string' && x !== '')
  const one = (v: unknown) => all(v)[0] ?? ''
  form.value = {
    since: q.since ? localValue(one(q.since)) : '',
    until: q.until ? localValue(one(q.until)) : '',
    principal: one(q.principal),
    type: all(q.type).join(', '),
  }
}

async function apply() {
  const since = rfc3339(form.value.since)
  const until = rfc3339(form.value.until)
  badTime.value = since === null || until === null
  if (since === null || until === null) return
  // Several types, separated by commas: a record of any of them matches.
  const types = form.value.type.split(',').map((x) => x.trim()).filter(Boolean)
  applied.value = {
    since, until,
    principal: form.value.principal.trim() || undefined,
    type: types.length > 1 ? types : types[0],
  }
  paged.reset()
  await paged.load()
}

async function clear() {
  form.value = { since: '', until: '', principal: '', type: '' }
  await apply()
}

async function exportTrail() {
  if (exporting.value || !hasPermission('audit:export')) return
  exporting.value = true
  try {
    const text = await api.exportAudit(applied.value)
    const count = text.split('\n').filter((line) => line.trim()).length
    const url = URL.createObjectURL(new Blob([text], { type: 'application/x-ndjson' }))
    const link = document.createElement('a')
    link.href = url
    link.download = `audit-${new Date().toISOString().replace(/[:.]/g, '-')}.jsonl`
    document.body.appendChild(link)
    link.click()
    link.remove()
    URL.revokeObjectURL(url)
    notice.value = msg('auditExported', { count })
    noticeKind.value = 'ok'
  } catch (e) {
    notice.value = requestError(e)
    noticeKind.value = 'error'
  } finally {
    exporting.value = false
  }
}

function detailOf(e: AuditEvent): Record<string, unknown> {
  return e.detail && typeof e.detail === 'object' ? e.detail as Record<string, unknown> : {}
}
/** Who acted, when somebody did: the actor id the server records beside the
 * affected account (ID-058). */
function actorOf(e: AuditEvent): string {
  const actor = detailOf(e).actor_id
  return typeof actor === 'string' ? actor : ''
}
function nameOf(id: string | undefined): string {
  return id ? names.value[id] ?? '' : ''
}
// The fields already shown in their own columns, and the bookkeeping beside
// them, are left out of the one-line summary.
const summarised = new Set(['actor_id', 'actor_subject', 'self', 'at'])
function summary(e: AuditEvent): string {
  return Object.entries(detailOf(e))
    .filter(([k, v]) => !summarised.has(k) && v !== '' && v !== null)
    .slice(0, 3)
    .map(([k, v]) => `${k}=${typeof v === 'string' ? v : JSON.stringify(v)}`)
    .join(' · ')
}

onMounted(() => {
  fromAddress()
  void apply()
})
</script>

<template>
  <PageHeader :title="t('auditTitle')" :sub="t('auditIntro')">
    <template #actions>
      <button :disabled="refreshing || exporting" @click="paged.load()">{{ t('refresh') }}</button>
      <button v-if="hasPermission('audit:export')" :disabled="exporting" :aria-busy="exporting" @click="exportTrail">
        {{ exporting ? t('auditExporting') : t('auditExport') }}
      </button>
    </template>
  </PageHeader>

  <form class="toolbar audit-filters" :aria-label="t('auditFilters')" @submit.prevent="apply">
    <label class="field">
      <span>{{ t('auditSince') }}</span>
      <input v-model="form.since" type="datetime-local" step="1" />
    </label>
    <label class="field">
      <span>{{ t('auditUntil') }}</span>
      <input v-model="form.until" type="datetime-local" step="1" />
    </label>
    <label class="field">
      <span>{{ t('auditPrincipal') }}</span>
      <input v-model="form.principal" type="text" autocomplete="off" spellcheck="false" />
    </label>
    <label class="field">
      <span>{{ t('auditType') }}</span>
      <input v-model="form.type" type="text" autocomplete="off" spellcheck="false" />
    </label>
    <div class="actions">
      <button class="primary" type="submit" :disabled="refreshing">{{ t('auditApply') }}</button>
      <button type="button" :disabled="refreshing" @click="clear">{{ t('auditClear') }}</button>
    </div>
  </form>
  <p v-if="badTime" class="field-error" role="alert">{{ t('auditBadTime') }}</p>

  <Notice :message="notice" :kind="noticeKind" @dismiss="notice = ''" />
  <Notice :message="error" kind="error" :retry="failed && !refreshing" @dismiss="error = ''" @retry="paged.load()" />
  <p v-if="stale" class="muted text-sm" role="status">{{ t('uxStale') }}</p>

  <p v-if="loading" class="empty">{{ t('loading') }}</p>
  <template v-else-if="loaded">
    <p v-if="!events.length" class="empty">{{ t('auditNone') }}</p>
    <div v-else class="table-scroll table-scroll--bounded" tabindex="0" role="region" :aria-label="t('auditTitle')">
      <table class="table table--compact">
        <caption class="sr-only">{{ t('auditTitle') }}</caption>
        <thead>
          <tr>
            <th scope="col">{{ t('auditColTime') }}</th>
            <th scope="col">{{ t('auditColEvent') }}</th>
            <th scope="col">{{ t('auditColSubject') }}</th>
            <th scope="col" class="fold-away">{{ t('auditColActor') }}</th>
            <th scope="col">{{ t('auditColDetail') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="e in events" :key="e.id">
            <td class="nowrap">{{ stamp(e.occurred_at) }}<span class="cell-sub">#{{ e.seq }}</span></td>
            <td><code class="tag tag--code">{{ e.event_type }}</code></td>
            <td>
              <template v-if="e.principal_id">
                {{ nameOf(e.principal_id) || '' }}
                <code class="id cell-sub" :title="e.principal_id">{{ shortSubject(e.principal_id) }}</code>
              </template>
              <span v-else class="muted">—</span>
              <span v-if="actorOf(e)" class="cell-sub cell-sub--folded">{{ t('auditColActor') }}: {{ nameOf(actorOf(e)) || shortSubject(actorOf(e)) }}</span>
            </td>
            <td class="fold-away">
              <template v-if="actorOf(e)">
                {{ nameOf(actorOf(e)) || '' }}
                <code class="id cell-sub" :title="actorOf(e)">{{ shortSubject(actorOf(e)) }}</code>
              </template>
              <span v-else class="muted">—</span>
            </td>
            <td class="detail-cell">
              <span class="text-sm">{{ summary(e) }}</span>
              <details>
                <summary class="text-sm">{{ t('auditDetailShow') }}</summary>
                <pre class="detail-json">{{ JSON.stringify(e.detail, null, 2) }}</pre>
              </details>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <LoadMore :cursor="paged.cursor.value" :loading="paged.loadingMore.value" :disabled="refreshing" @more="paged.loadMore" />
  </template>
</template>

<style scoped>
.audit-filters {
  align-items: flex-end;
}

.nowrap {
  white-space: nowrap;
}

.detail-cell {
  max-width: 28rem;
  overflow-wrap: anywhere;
}

.detail-json {
  margin: var(--space-2) 0 0;
  padding: var(--space-2);
  max-height: 16rem;
  overflow: auto;
  font-size: var(--text-xs);
  background: var(--c-surface-sunken);
  border-radius: var(--radius-2);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
</style>
