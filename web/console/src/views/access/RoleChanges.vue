<script setup lang="ts">
// 異動紀錄: role assignments and removals, read from the audit trail
// (role_granted, role_revoked). A change an OIDC claim made has no operator:
// the system made it while syncing the sign-in claim.
import { computed, onMounted, ref } from 'vue'
import { RouterLink } from 'vue-router'
import * as api from '../../api'
import type { AuditEvent, Principal, Role } from '../../api'
import AppIcon from '../../components/AppIcon.vue'
import InfoNote from '../../components/InfoNote.vue'
import LoadMore from '../../components/LoadMore.vue'
import Notice from '../../components/Notice.vue'
import UserAvatar from '../../components/UserAvatar.vue'
import { t } from '../../i18n'
import { usePagedList } from '../../paging'
import { roleName } from '../../permissionText'
import { hasPermission, useRequestState } from '../../requestState'
import { browserTimeZone, inferredTimeZone } from '../../timezone'

const props = defineProps<{ roles: Role[]; user: string }>()
const emit = defineEmits<{ role: [role: string] }>()

const GRANTED = 'role_granted'
const REVOKED = 'role_revoked'

const range = ref<'7' | '30' | 'all'>('7')
const kind = ref<'' | typeof GRANTED | typeof REVOKED>('')
const who = ref(props.user)
const applied = ref({ range: range.value, kind: kind.value, who: who.value })

const events = ref<AuditEvent[]>([])
const names = ref<Record<string, string>>({})
const selected = ref('')
const { loading, refreshing, failed, stale, error, run } = useRequestState()

function query(f = applied.value): api.AuditQuery {
  const since = f.range === 'all' ? undefined : new Date(Date.now() - Number(f.range) * 86400_000).toISOString()
  return { type: f.kind ? [f.kind] : [GRANTED, REVOKED], principal: f.who || undefined, since }
}
const paged = usePagedList(events, run, async (cursor) => {
  const body = await api.listAuditEvents(query(), { cursor })
  names.value = { ...names.value, ...body.names }
  return { items: body.events, next: body.next_cursor }
}, (e) => e.id)

async function search() {
  applied.value = { range: range.value, kind: kind.value, who: who.value }
  selected.value = ''
  paged.reset()
  await paged.load()
}
async function reset() {
  range.value = '7'
  kind.value = ''
  who.value = ''
  await search()
}

// The people to choose from: the first page of users, when the account may
// read them. Without users:read the trail is still readable, unfiltered.
const people = ref<Principal[]>([])
const mayReadUsers = hasPermission('users:read')
// The trail needs only audit:read; the roles it names open only for roles:assign.
const mayReadRoles = hasPermission('roles:assign')
onMounted(async () => {
  await search()
  if (mayReadUsers) {
    try {
      people.value = (await api.listUsers({ limit: 200 })).users
    } catch {
      // The picker is a convenience; the trail above does not depend on it.
    }
  }
})

function detailOf(e: AuditEvent): Record<string, unknown> {
  return e.detail && typeof e.detail === 'object' ? e.detail as Record<string, unknown> : {}
}
const roleOf = (e: AuditEvent) => String(detailOf(e).role ?? '')
const actorOf = (e: AuditEvent) => (typeof detailOf(e).actor_id === 'string' ? detailOf(e).actor_id as string : '')
const fromClaim = (e: AuditEvent) => detailOf(e).source === 'claim'
const nameOf = (id?: string) => (id ? names.value[id] ?? '' : '')
const builtin = (role: string) => props.roles.find((r) => r.name === role)?.builtin ?? false

const dateOf = (v: string) => new Date(v).toLocaleDateString()
const timeOf = (v: string) => new Date(v).toLocaleTimeString()

// A fixed offset (Etc/GMT-8, as Windows reports one without daylight saving)
// reads as the place it was inferred to be, the way the rest of the console does.
const zone = computed(() => inferredTimeZone.value ?? browserTimeZone.value)

/** The trail as the audit page shows it, with this tab's filter. */
const auditLink = computed(() => {
  const q = query()
  return { path: '/audit', query: { type: q.type as string[], ...(q.principal ? { principal: q.principal } : {}), ...(q.since ? { since: q.since } : {}) } }
})
/** One record on the audit page: its type and account, within its second.
 * The audit page's bounds are instants and its form keeps whole seconds, so
 * the window is the record's second up to the next one -- `until` at the same
 * second would end before a record made a few milliseconds into it. */
function rawLink(e: AuditEvent) {
  const at = new Date(e.occurred_at)
  at.setMilliseconds(0)
  const since = at.toISOString().replace('.000Z', 'Z')
  const until = new Date(at.getTime() + 1000).toISOString().replace('.000Z', 'Z')
  return { path: '/audit', query: { type: e.event_type, ...(e.principal_id ? { principal: e.principal_id } : {}), since, until } }
}
</script>

<template>
  <InfoNote class="intro">{{ t('changesIntro') }}</InfoNote>

  <form class="toolbar" @submit.prevent="search()">
    <label class="sr-only" for="changes-range">{{ t('changesRange') }}</label>
    <select id="changes-range" v-model="range">
      <option value="7">{{ t('changesRange7') }}</option>
      <option value="30">{{ t('changesRange30') }}</option>
      <option value="all">{{ t('changesRangeAll') }}</option>
    </select>
    <label class="sr-only" for="changes-kind">{{ t('changesKind') }}</label>
    <select id="changes-kind" v-model="kind">
      <option value="">{{ t('changesKindAll') }}</option>
      <option :value="GRANTED">{{ t('changesKindGranted') }}</option>
      <option :value="REVOKED">{{ t('changesKindRevoked') }}</option>
    </select>
    <template v-if="mayReadUsers">
      <label class="sr-only" for="changes-user">{{ t('changesUserLabel') }}</label>
      <select id="changes-user" v-model="who">
        <option value="">{{ t('changesPickUser') }}</option>
        <option v-if="who && !people.some((p) => p.id === who)" :value="who">{{ nameOf(who) || who }}</option>
        <option v-for="p in people" :key="p.id" :value="p.id">{{ p.subject ? `${p.display_name || p.subject} (${p.subject})` : p.display_name || p.id }}</option>
      </select>
    </template>
    <button type="submit" class="primary">{{ t('changesQuery') }}</button>
    <button type="button" @click="reset()">{{ t('changesReset') }}</button>
    <span class="toolbar__count">{{ t('changesLoaded', { count: events.length }) }} · {{ t('changesOrder', { tz: zone }) }}</span>
    <RouterLink class="btn open-audit" :to="auditLink">{{ t('changesOpenAudit') }} <AppIcon name="external" :size="16" /></RouterLink>
  </form>

  <Notice :message="error" kind="error" :retry="failed && !refreshing" @dismiss="error = ''" @retry="paged.load()" />
  <p v-if="stale" class="muted text-sm" role="status">{{ t('uxStale') }}</p>
  <p v-if="loading" class="empty">{{ t('loading') }}</p>
  <p v-else-if="!events.length" class="empty">{{ t('changesNone') }}</p>
  <div v-else class="table-scroll table-scroll--bounded" tabindex="0" role="region" :aria-label="t('changesEvents')">
    <table class="table table--compact table--middle">
      <caption class="sr-only">{{ t('changesEvents') }}</caption>
      <thead>
        <tr>
          <th scope="col">{{ t('changesColTime') }}</th>
          <th scope="col">{{ t('changesColOperator') }}</th>
          <th scope="col">{{ t('changesColUser') }}</th>
          <th scope="col">{{ t('changesColChange') }}</th>
          <th scope="col">{{ t('changesColRole') }}</th>
          <th scope="col"><span class="sr-only">{{ t('colActionsLabel') }}</span></th>
        </tr>
      </thead>
      <tbody>
        <template v-for="e in events" :key="e.id">
          <tr :class="{ 'is-selected': e.id === selected }">
            <td class="when"><span>{{ dateOf(e.occurred_at) }}</span><span>{{ timeOf(e.occurred_at) }}</span></td>
            <td>
              <span v-if="fromClaim(e)" class="who">
                <span class="system-icon"><AppIcon name="gear" :size="16" /></span>
                <span class="who__text"><span>{{ t('changesSystem') }}</span><span class="muted text-sm">{{ t('changesClaimSync') }}</span></span>
              </span>
              <span v-else class="who">
                <UserAvatar :name="nameOf(actorOf(e)) || '?'" />
                <span class="who__text"><span class="truncate">{{ nameOf(actorOf(e)) || actorOf(e) || '—' }}</span></span>
              </span>
            </td>
            <td>
              <span class="who">
                <UserAvatar :name="nameOf(e.principal_id) || '?'" />
                <span class="who__text"><span class="truncate">{{ nameOf(e.principal_id) || e.principal_id || t('changesUnknownUser') }}</span></span>
              </span>
            </td>
            <td>
              <span class="tag" :class="e.event_type === GRANTED ? 'tag--accent' : ''">
                {{ e.event_type === GRANTED ? t('changesKindGranted') : t('changesKindRevoked') }}
              </span>
            </td>
            <td><code class="tag tag--code">{{ roleOf(e) }}</code></td>
            <td>
              <button type="button" class="link" :aria-expanded="e.id === selected" :aria-controls="`change-${e.id}`"
                :aria-label="t('changesShowDetail', { time: `${dateOf(e.occurred_at)} ${timeOf(e.occurred_at)}` })"
                @click="selected = selected === e.id ? '' : e.id"><AppIcon name="chevron" :size="16" class="chevron" /></button>
            </td>
          </tr>
          <tr v-if="e.id === selected" class="detail-row">
            <td colspan="6">
              <div :id="`change-${e.id}`" class="detail" role="region" :aria-label="t('changesDetail')">
                <p>{{ t(e.event_type === GRANTED ? 'changesSentenceGranted' : 'changesSentenceRevoked',
                  { role: roleOf(e), name: nameOf(e.principal_id) || e.principal_id || t('changesUnknownUser') }) }}</p>
                <dl class="facts">
                  <dt>{{ t('changesColTime') }}</dt><dd>{{ dateOf(e.occurred_at) }} {{ timeOf(e.occurred_at) }} · {{ zone }}</dd>
                  <dt>{{ t('changesTrigger') }}</dt><dd>{{ fromClaim(e) ? t('changesByClaim') : t('changesByAdmin') }}</dd>
                  <dt>{{ t('changesColRole') }}</dt>
                  <dd><span class="tag">{{ roleOf(e) }}</span> <span v-if="builtin(roleOf(e))" class="tag tag--accent">{{ t('roleBuiltin') }}</span></dd>
                  <dt>{{ t('changesEventType') }}</dt><dd><code class="tag tag--code">{{ e.event_type }}</code></dd>
                </dl>
                <p class="links">
                  <button v-if="mayReadRoles" type="button" class="link with-arrow" @click="emit('role', roleOf(e))">
                    {{ t('changesViewRole', { role: roleName(roleOf(e)) }) }} <AppIcon name="arrow" :size="16" />
                  </button>
                  <RouterLink class="with-arrow" :to="rawLink(e)">{{ t('changesRawEvent') }} <AppIcon name="arrow" :size="16" /></RouterLink>
                </p>
              </div>
            </td>
          </tr>
        </template>
      </tbody>
    </table>
  </div>
  <LoadMore :cursor="paged.cursor.value" :loading="paged.loadingMore.value" @more="paged.loadMore()" />

  <InfoNote tone="quiet" icon="lock" class="page-foot">{{ t('changesNeedAudit') }}</InfoNote>
</template>

<style scoped>
.intro { margin-bottom: var(--space-4); }
.open-audit { display: inline-flex; align-items: center; gap: var(--space-1); }
/* The cell stays a table cell: as a grid it ended above the row and drew its
   line there. The date and the time stack inside it. */
.when { white-space: nowrap; font-size: var(--text-sm); }
.when span { display: block; }
.who { display: flex; align-items: center; gap: var(--space-2); min-width: 0; }
.who__text { display: grid; min-width: 0; }
.system-icon { display: inline-grid; place-items: center; inline-size: 2rem; block-size: 2rem; border-radius: 50%; background: var(--c-surface-sunken); color: var(--c-text-muted); }
tr.is-selected td { background: var(--c-selected); }
button[aria-expanded="true"] .chevron { transform: rotate(90deg); }
.detail-row td { background: var(--c-surface-sunken); padding: var(--space-3) var(--space-4); }
.detail { display: grid; gap: var(--space-2); }
.facts { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: var(--space-2) var(--space-4); font-size: var(--text-sm); margin: 0; }
.facts dt { color: var(--c-text-muted); }
.facts dd { margin: 0; }
.links { display: flex; flex-wrap: wrap; gap: var(--space-4); }
.with-arrow { display: inline-flex; align-items: center; gap: var(--space-1); }
.page-foot { margin-top: var(--space-4); }
</style>
