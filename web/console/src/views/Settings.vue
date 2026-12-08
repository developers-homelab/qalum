<script setup lang="ts">
// Settings is the one place settings are seen and changed
// (DESIGN.qalum-settings.md): personal settings, which every account has,
// and system settings, whose pages each appear to whoever holds the
// permission that manages them. Every value shows where it comes from -- the
// account's own value, the server-wide value, the deployment configuration or
// the built-in default -- and when a change takes effect.
//
// A page's changes are saved together, or not at all; leaving with unsaved
// changes asks first.
import { computed, onMounted, ref, watch } from 'vue'
import { onBeforeRouteLeave, onBeforeRouteUpdate, useRoute, useRouter } from 'vue-router'
import * as api from '../api'
import type { SettingList, SettingScope, SettingsBody, SettingView } from '../api'
import AppIcon from '../components/AppIcon.vue'
import InfoNote from '../components/InfoNote.vue'
import Notice from '../components/Notice.vue'
import PageHeader from '../components/PageHeader.vue'
import TabBar from '../components/TabBar.vue'
import type { TabItem } from '../components/TabBar.vue'
import { ask } from '../confirm'
import { msg, t } from '../i18n'
import type { Deferred, Messages } from '../i18n'
import { hasPermission, requestError, useRequestState } from '../requestState'
import { applyLabel, enumLabel, providerLabel, settingLabel, sourceLabel } from '../settingText'
import SearchField from '../components/SearchField.vue'
import OidcProviders from './OidcProviders.vue'
import DomainList from './settings/DomainList.vue'
import RemotePolicy from './settings/RemotePolicy.vue'
import SettingField from './settings/SettingField.vue'

type Scope = 'personal' | 'system'

const route = useRoute()
const router = useRouter()

const canSettings = computed(() => hasPermission('settings:write'))
const canRemote = computed(() => hasPermission('remote:manage'))
const seesRemote = computed(() => hasPermission('remote:enable') || hasPermission('remote:use'))

/** The pages of each scope the caller may see, in order. */
const pages = computed<Record<Scope, string[]>>(() => ({
  personal: ['security', ...(seesRemote.value ? ['my-remote'] : [])],
  system: [
    ...(canSettings.value ? ['console', 'identity', 'oidc'] : []),
    ...(canRemote.value ? ['remote'] : []),
    ...(canSettings.value ? ['tunnels', 'limits', 'audit', 'deployment', 'sources'] : []),
  ],
}))

const scope = computed<Scope>(() => (route.params.scope === 'system' && pages.value.system.length ? 'system' : 'personal'))
const page = computed(() => {
  const want = String(route.params.page ?? '')
  return pages.value[scope.value].includes(want) ? want : pages.value[scope.value][0]
})
const apiScope = computed<SettingScope>(() => (scope.value === 'system' ? 'global' : 'user'))
const writesAs = computed(() => (scope.value === 'system' ? 'global' : 'user'))

const bodies = ref<Partial<Record<SettingScope, SettingsBody>>>({})
const state = useRequestState()
const edits = ref<Record<string, string | null>>({})
const saving = ref(false)
const notice = ref<Deferred | string>('')
const noticeKind = ref<'ok' | 'error'>('ok')
const errorFor = ref('')

const body = computed(() => bodies.value[apiScope.value])
const fields = computed<SettingView[]>(() => (body.value?.settings ?? []).filter((s) =>
  s.group === page.value || (scope.value === 'system' && page.value === 'identity' && s.group === 'security')))
const domains = computed<SettingList | undefined>(() => body.value?.lists.find((l) => l.name === 'domains'))
const dirtyCount = computed(() => Object.keys(edits.value).length)
const readOnlyPage = computed(() => page.value === 'deployment' ||
  (fields.value.length > 0 && fields.value.every((f) => !f.writable) && page.value !== 'tunnels'))
/** Pages with a component of their own instead of setting rows. */
const custom = computed(() => ['oidc', 'remote', 'sources', 'my-remote'].includes(page.value))

function report(message: Deferred | string, kind: 'ok' | 'error' = 'ok') {
  notice.value = message
  noticeKind.value = kind
}

async function load(which: SettingScope = apiScope.value) {
  if (which === 'global' && !pages.value.system.some((p) => p !== 'remote')) return
  await state.run(async () => {
    // Read first, then merge: the two scopes load side by side, and merging
    // into the value read before the wait would drop the other's answer.
    const body = await api.getSettings(which)
    bodies.value = { ...bodies.value, [which]: body }
  })
}

function change(name: string, value: string | null | undefined) {
  const next = { ...edits.value }
  if (value === undefined) delete next[name]
  else next[name] = value
  edits.value = next
}

async function save() {
  if (!dirtyCount.value || saving.value) return
  saving.value = true
  errorFor.value = ''
  try {
    const next = await api.setSettings(apiScope.value, edits.value)
    bodies.value = { ...bodies.value, [apiScope.value]: next }
    edits.value = {}
    report(msg('settingsSaved'))
  } catch (e) {
    if (e instanceof api.ApiError && typeof e.body?.setting === 'string') errorFor.value = e.body.setting
    report(requestError(e), 'error')
  } finally {
    saving.value = false
  }
}

function discard() {
  edits.value = {}
  errorFor.value = ''
}

async function mayLeave(): Promise<boolean> {
  if (!dirtyCount.value) return true
  const leave = await ask({ message: msg('settingsLeave'), confirmLabel: msg('settingsLeaveDiscard'), danger: true })
  if (leave) discard()
  return leave
}

onBeforeRouteLeave(mayLeave)
onBeforeRouteUpdate(mayLeave)

function go(next: Scope, nextPage?: string) {
  void router.push({ name: 'settings', params: { scope: next, page: nextPage ?? pages.value[next][0] } })
}

const scopeTabs = computed<TabItem[]>(() => [
  { id: 'personal', label: t('settingsScopePersonal') },
  ...(pages.value.system.length ? [{ id: 'system', label: t('settingsScopeSystem') }] : []),
])

const pageTitle = (p: string) => t(`settingsPage_${p}` as keyof Messages)
const pageIntro = (p: string) => t(`settingsPageIntro_${p}` as keyof Messages)

// --- my Remote (read-only) ---
const myRemote = computed(() => bodies.value.user?.settings.find((s) => s.name === 'remote.access'))
const myRemoteOwn = computed(() => myRemote.value?.chain.find((l) => l.provider === 'user'))
const myRemoteSystem = computed(() => myRemote.value?.chain.find((l) => l.provider !== 'user' && l.has))

// --- sources ---
// Every server-wide setting, some forty: grouped by the page it belongs to,
// in the pages' order, and narrowed by a search, a page and whether the value
// is anything but the built-in default. It was one alphabetical list of keys,
// several windows long, with only the page to narrow it.
const sourceGroup = ref('')
const sourceSearch = ref('')
const sourceChanged = ref(false)
const allSources = computed(() => bodies.value.global?.settings ?? [])
/** The groups in the order of the pages, then any without a page of its own. */
const sourceGroups = computed(() => {
  const byPage = pages.value.system.filter((p) => !['sources', 'oidc'].includes(p))
  const present = [...new Set(allSources.value.map((s) => s.group))]
  return [...byPage.filter((g) => present.includes(g)), ...present.filter((g) => !byPage.includes(g))]
})
function shownValue(s: SettingView): string {
  if (s.secret || !s.has_value) return ''
  return s.kind === 'enum' ? enumLabel(s.name, s.value) : s.value
}
const sourceRows = computed(() => {
  const q = sourceSearch.value.trim().toLowerCase()
  return allSources.value.filter((s) => (!sourceGroup.value || s.group === sourceGroup.value)
    && (!sourceChanged.value || (s.provider !== 'default' && s.provider !== ''))
    && (!q || s.name.toLowerCase().includes(q) || settingLabel(s.name).toLowerCase().includes(q)
      || shownValue(s).toLowerCase().includes(q)))
})
const sourceSections = computed(() => sourceGroups.value
  .map((group) => ({ group, rows: sourceRows.value.filter((s) => s.group === group) }))
  .filter((section) => section.rows.length))
const closedGroups = ref(new Set<string>())
const sourceFiltering = computed(() => !!sourceSearch.value.trim() || sourceChanged.value)
/** A search or a filter opens every group: a match inside a closed one is a match nobody sees. */
const groupOpen = (group: string) => sourceFiltering.value || !closedGroups.value.has(group)
function toggleGroup(group: string) {
  const next = new Set(closedGroups.value)
  if (next.has(group)) next.delete(group)
  else next.add(group)
  closedGroups.value = next
}
/** Where a deployment value came from: file, environment or command line (SET-009). */
const configSourceOf = (s: SettingView) => s.chain.find((l) => l.provider === 'config')?.source ?? ''
const openRow = ref('')

watch(apiScope, (next) => {
  if (!bodies.value[next]) void load(next)
})
watch(page, () => {
  notice.value = ''
  errorFor.value = ''
})

onMounted(async () => {
  // One request state serves both scopes and runs one read at a time, so
  // the two are read in turn rather than side by side.
  await load('user')
  if (scope.value === 'system') await load('global')
})
</script>

<template>
  <PageHeader :title="t('settingsTitle')" :sub="t('settingsIntro')" />

  <TabBar :tabs="scopeTabs" :active="scope" :label="t('settingsScopeLabel')" id-prefix="settings-tab"
    panel="settings-panel" @select="(s) => go(s as Scope)" />

  <div id="settings-panel" class="layout" role="tabpanel"
    :aria-labelledby="scope === 'system' ? 'settings-tab-system' : 'settings-tab-personal'">
    <nav class="pages" :aria-label="t('settingsPagesLabel')">
      <p class="muted text-xs">
        {{ t('settingsPageCount', { scope: scope === 'system' ? t('settingsScopeSystem') : t('settingsScopePersonal'), n: pages[scope].length }) }}
      </p>
      <ol>
        <li v-for="(p, i) in pages[scope]" :key="p">
          <RouterLink :to="{ name: 'settings', params: { scope, page: p } }"
            :aria-current="p === page ? 'page' : undefined" :class="{ 'is-active': p === page }">
            <span class="num" aria-hidden="true">{{ String(i + 1).padStart(2, '0') }}</span>{{ pageTitle(p) }}
          </RouterLink>
        </li>
      </ol>
    </nav>

    <section class="content" aria-labelledby="settings-page-title">
      <h2 id="settings-page-title">{{ pageTitle(page) }}</h2>
      <p class="muted">{{ pageIntro(page) }}</p>

      <Notice :message="notice" :kind="noticeKind" @dismiss="notice = ''" />
      <Notice :message="state.error.value" kind="error" :retry="state.failed.value && !state.refreshing.value"
        @dismiss="state.error.value = ''" @retry="load()" />

      <OidcProviders v-if="page === 'oidc'" />
      <RemotePolicy v-else-if="page === 'remote'" />

      <template v-else-if="page === 'my-remote'">
        <p v-if="!myRemote" class="empty">{{ t('loading') }}</p>
        <div v-else class="my-remote panel">
          <p class="result">
            <span class="muted">{{ t('myRemoteResult') }}</span>
            <strong>{{ myRemote.value === 'allow' ? t('remoteAllowed') : t('remoteDenied') }}</strong>
          </p>
          <dl class="facts">
            <dt>{{ t('myRemoteOwn') }}</dt>
            <dd>{{ myRemoteOwn?.has ? enumLabel('remote.access', myRemoteOwn.value) : t('myRemoteFollow') }}</dd>
            <dt>{{ t('myRemoteSystem') }}</dt>
            <dd>{{ myRemoteSystem ? enumLabel('remote.access', myRemoteSystem.value) : '' }}</dd>
            <dt>{{ t('myRemoteFrom') }}</dt>
            <dd>{{ myRemote.provider ? providerLabel(myRemote.provider) : '' }}</dd>
            <dt>{{ t('myRemoteWho') }}</dt>
            <dd>{{ t('myRemoteWhoText') }}</dd>
          </dl>
          <InfoNote tone="quiet">{{ t('myRemoteNote') }}</InfoNote>
        </div>
      </template>

      <template v-else-if="page === 'sources'">
        <form class="toolbar sources-toolbar" role="search" @submit.prevent>
          <SearchField v-model="sourceSearch" :label="t('sourcesSearch')" />
          <label class="sr-only" for="sources-group">{{ t('sourcesFilterGroup') }}</label>
          <select id="sources-group" v-model="sourceGroup">
            <option value="">{{ t('sourcesFilterAll') }}</option>
            <option v-for="g in sourceGroups" :key="g" :value="g">{{ pageTitle(g) }}</option>
          </select>
          <label class="check">
            <input v-model="sourceChanged" type="checkbox" />
            <span>{{ t('sourcesOnlyChanged') }}</span>
          </label>
          <span class="toolbar__count">{{ t('sourcesShown', { shown: sourceRows.length, total: allSources.length }) }}</span>
        </form>
        <p v-if="state.loading.value && !bodies.global" class="empty">{{ t('loading') }}</p>
        <p v-else-if="!sourceSections.length" class="empty">{{ t('sourcesNone') }}</p>
        <div v-else class="table-scroll table-scroll--bounded" tabindex="0" role="region" :aria-label="pageTitle('sources')">
          <table class="table table--compact table--middle sources">
            <caption class="sr-only">{{ pageTitle('sources') }}</caption>
            <thead>
              <tr>
                <th scope="col">{{ t('sourcesColSetting') }}</th>
                <th scope="col">{{ t('sourcesColValue') }}</th>
                <th scope="col">{{ t('sourcesColSource') }}</th>
                <th scope="col" class="fold-away">{{ t('sourcesColApply') }}</th>
              </tr>
            </thead>
            <tbody v-for="section in sourceSections" :key="section.group">
              <tr class="sources__group">
                <th scope="rowgroup" colspan="4">
                  <button type="button" class="sources__toggle" :aria-expanded="groupOpen(section.group)"
                    :disabled="sourceFiltering" @click="toggleGroup(section.group)">
                    <AppIcon name="chevron" :size="14" class="sources__chevron" />
                    {{ pageTitle(section.group) }} <span class="count">{{ section.rows.length }}</span>
                  </button>
                </th>
              </tr>
              <template v-if="groupOpen(section.group)">
                <template v-for="s in section.rows" :key="s.name">
                  <tr>
                    <td>
                      <span class="sources__name">
                        <button type="button" class="link" :aria-expanded="openRow === s.name"
                          @click="openRow = openRow === s.name ? '' : s.name">{{ settingLabel(s.name) }}</button>
                        <code class="sources__key">{{ s.name }}</code>
                      </span>
                      <span class="cell-sub cell-sub--folded">{{ applyLabel(s.apply) }}</span>
                    </td>
                    <td class="value">
                      <span v-if="s.secret">{{ s.has_value ? t('settingsSecretSet') : t('settingsSecretUnset') }}</span>
                      <code v-else-if="s.has_value">{{ shownValue(s) }}</code>
                      <span v-else class="muted">{{ t('settingsNoValue') }}</span>
                    </td>
                    <td>
                      <span v-if="s.provider" class="tag" :class="s.provider === 'global' ? 'tag--accent' : 'tag--code'">{{ providerLabel(s.provider) }}</span>
                      <span v-if="s.provider === 'config' && configSourceOf(s)" class="cell-sub">{{ sourceLabel(configSourceOf(s)) }}</span>
                    </td>
                    <td class="text-sm fold-away">{{ applyLabel(s.apply) }}</td>
                  </tr>
                  <tr v-if="openRow === s.name" class="chain-row">
                    <td colspan="4">
                      <ol class="chain">
                        <li v-for="l in s.chain" :key="l.provider" :class="{ current: l.provider === s.provider }">
                          {{ providerLabel(l.provider) }}<template v-if="l.provider === 'config' && l.source"> · {{ sourceLabel(l.source) }}</template>:
                          <span v-if="s.secret">{{ l.has ? t('settingsSecretSet') : t('settingsNoValue') }}</span>
                          <code v-else-if="l.has">{{ l.value === '' ? '""' : l.value }}</code>
                          <span v-else class="muted">{{ t('settingsNoValue') }}</span>
                          <span v-if="l.provider === s.provider" class="muted"> · {{ t('settingsChainCurrent') }}</span>
                        </li>
                      </ol>
                    </td>
                  </tr>
                </template>
              </template>
            </tbody>
          </table>
        </div>
        <InfoNote tone="quiet">{{ t('sourcesSecretNote') }} {{ t('sourcesOrderNote') }}</InfoNote>
      </template>

      <template v-if="!custom">
        <InfoNote v-if="readOnlyPage" tone="quiet">{{ t('settingsReadOnlyPage') }}</InfoNote>
        <p v-if="state.loading.value && !body" class="empty">{{ t('loading') }}</p>
        <div v-else class="fields">
          <SettingField v-for="s in fields" :key="s.name" :setting="s" :scope="writesAs"
            :edit="s.name in edits ? edits[s.name] : undefined" :class="{ 'has-error': errorFor === s.name }"
            @change="(v) => change(s.name, v)" />
        </div>
        <div v-if="fields.some((f) => f.writable)" class="savebar" role="region" :aria-label="t('settingsSave')">
          <p class="text-sm" role="status">
            <AppIcon v-if="!dirtyCount" name="check" :size="15" />
            {{ dirtyCount ? t('settingsUnsaved', { n: dirtyCount }) : t('settingsAllSaved') }}
          </p>
          <div class="actions">
            <button v-if="dirtyCount" type="button" :disabled="saving" @click="discard">{{ t('settingsDiscard') }}</button>
            <button type="button" class="primary" :disabled="!dirtyCount || saving" @click="save">
              {{ saving ? t('saving') : t('settingsSave') }}
            </button>
          </div>
        </div>
        <DomainList v-if="page === 'tunnels' && domains" :list="domains" :next-index="body?.next_index?.domains ?? 0"
          @saved="(b) => (bodies = { ...bodies, global: b })" @notice="report" />
      </template>
    </section>
  </div>
</template>

<style scoped>
.layout {
  display: grid;
  grid-template-columns: 15rem minmax(0, 1fr);
  gap: var(--space-6);
  align-items: start;
}

/* The pages stay beside a long page rather than scrolling away above it. */
.pages {
  position: sticky;
  top: var(--space-4);
}

.pages ol {
  list-style: none;
  margin: var(--space-2) 0 0;
  padding: 0;
  display: grid;
  gap: var(--space-1);
}

.pages a {
  display: flex;
  gap: var(--space-2);
  align-items: baseline;
  min-height: 44px;
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-2);
  color: var(--c-text-muted);
  text-decoration: none;
}

.pages a:hover {
  background: var(--c-surface-hover);
  color: var(--c-text);
}

.pages a.is-active {
  background: var(--c-selected);
  color: var(--c-text);
  font-weight: 600;
}

.num {
  font-variant-numeric: tabular-nums;
  color: var(--c-text-muted);
  font-size: var(--text-xs);
}

.content {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.fields :deep(.has-error) {
  box-shadow: inset 3px 0 0 var(--c-danger);
}

.savebar {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: var(--space-3);
  flex-wrap: wrap;
  padding: var(--space-3) var(--space-4);
  margin-top: var(--space-4);
  background: var(--c-surface-raised);
  border: 1px solid var(--c-line);
  border-radius: var(--radius-3);
}

.my-remote .result {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}

.my-remote .result strong {
  font-size: var(--text-2xl);
}

.facts {
  display: grid;
  grid-template-columns: max-content 1fr;
  gap: var(--space-2) var(--space-4);
  margin: var(--space-4) 0;
}

.facts dt {
  color: var(--c-text-muted);
}

.sources-toolbar {
  margin-bottom: 0;
}

/* One line a setting: its name, then its key beside it rather than under it,
   which made every row two lines and the page several windows long. */
.sources__name {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  column-gap: var(--space-2);
}

.sources__key {
  font-family: var(--font-mono);
  font-size: var(--text-xs);
  color: var(--c-text-muted);
  overflow-wrap: anywhere;
}

.sources td {
  padding-block: var(--space-1);
}

.sources__group th {
  background: var(--c-surface-sunken);
  padding-block: var(--space-1);
}

.sources__toggle {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  border: 0;
  background: none;
  padding: 0;
  font-weight: 600;
  color: var(--c-text);
}

.sources__toggle:disabled {
  opacity: 1;
}

.sources__toggle[aria-expanded='true'] .sources__chevron {
  transform: rotate(90deg);
}

/* Each group is its own tbody; the shared table drops the line under a
   tbody's last row, so between groups it is put back. */
.sources tbody:not(:last-child) tr:last-child td {
  border-bottom: 1px solid var(--c-line);
}

.value code {
  overflow-wrap: anywhere;
}

.chain {
  margin: 0;
  padding-left: var(--space-5);
}

.chain li {
  display: flex;
  flex-wrap: wrap;
  gap: 0 var(--space-2);
}

.chain li.current {
  font-weight: 600;
}

@media (max-width: 700px) {
  .layout {
    grid-template-columns: minmax(0, 1fr);
  }

  .pages {
    position: static;
  }

  .pages ol {
    display: flex;
    flex-wrap: wrap;
  }
}
</style>
