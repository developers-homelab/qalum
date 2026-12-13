<script setup lang="ts">
import { computed, nextTick, onMounted, ref } from 'vue'
import { onBeforeRouteLeave, useRoute, useRouter } from 'vue-router'
import TabBar from '../components/TabBar.vue'
import * as api from '../api'
import type { ApiKey, DeviceKey, ExternalIdentity } from '../api'
import ApiKeyTable from '../components/ApiKeyTable.vue'
import InfoNote from '../components/InfoNote.vue'
import DeviceTable from '../components/DeviceTable.vue'
import LoadMore from '../components/LoadMore.vue'
import Notice from '../components/Notice.vue'
import PageHeader from '../components/PageHeader.vue'
import { ask } from '../confirm'
import { shortSubject } from '../format'
import { msg, t } from '../i18n'
import type { Deferred } from '../i18n'
import { usePagedList } from '../paging'
import { can, hasPassword } from '../session'
import { hasPermission, requestError, useRequestState } from '../requestState'

const keys = ref<DeviceKey[]>([])
const apiKeys = ref<ApiKey[]>([])
const identities = ref<ExternalIdentity[]>([])
const route = useRoute(), router = useRouter()
const credentialTabs = computed(() => [
  ...(can('devicekeys:read') ? [{ id: 'devices', label: t('myDeviceKeys') }] : []),
  ...(can('apikeys:read') || hasPermission('apikeys:create') ? [{ id: 'api', label: t('myApiKeys') }] : []),
  { id: 'identities', label: t('myIdentities') },
])
const credentialTab = computed(() => credentialTabs.value.find(tab => tab.id === route.query.tab)?.id || credentialTabs.value[0].id)
function selectCredential(id: string) { void router.replace({ query: { ...route.query, tab: id } }) }
// AUTH-026: whether approving one of this account's logins asks for a code.
// Null until read, so the switch never shows a value the server did not give.
const busy = ref(new Set<string>())
// An account with no password whose one sign-in this is cannot lose it: the
// server refuses, and an account made through an identity provider can neither
// set a password nor bind a second provider (binding needs a local password).
// The list is paged: one shown is the only one only when no page follows.
const onlySignIn = computed(() => identities.value.length === 1 && !identitiesPaged.cursor.value && !hasPassword.value)
// One action runs at a time, so the key being acted on is the only one busy.
const busyId = computed(() => busy.value.values().next().value ?? null)
const notice = ref<Deferred | string>('')
const noticeKind = ref<'ok' | 'error'>('ok')
const { loading: devicesLoading, refreshing: devicesRefreshing, loaded: devicesLoaded, stale: devicesStale, error: devicesError, run: readDevices } = useRequestState()
const { loading: apiLoading, refreshing: apiRefreshing, loaded: apiLoaded, stale: apiStale, error: apiError, run: readAPI } = useRequestState()
const { loading: identitiesLoading, refreshing: identitiesRefreshing, loaded: identitiesLoaded, stale: identitiesStale, error: identitiesError, run: readIdentities } = useRequestState()

// The secret is independent of all list requests and is never persisted.
const newSecret = ref('')
const newLabel = ref('')
const newKeyInput = ref<HTMLInputElement | null>(null)
const copied = ref(false)
const copyFeedback = ref<Deferred | string>('')
const secretHeading = ref<HTMLElement | null>(null)

function report(message: Deferred | string, kind: 'ok' | 'error' = 'ok') {
  notice.value = message
  noticeKind.value = kind
}

// AUTH-027: an approval lands here with the key it just made, and the offer to
// revoke it is made once, on arrival. The id comes from history state, which
// only the approval page sets -- a link cannot make this page announce an
// approval nobody made -- and it is taken out again so a reload shows the
// ordinary list.
function takeApprovedKey(): string {
  const { approvedKey, ...rest } = (history.state ?? {}) as Record<string, unknown>
  if (typeof approvedKey !== 'string' || !approvedKey) return ''
  history.replaceState(rest, '')
  return approvedKey
}
const approvedKeyId = ref(takeApprovedKey())
if (approvedKeyId.value) report(msg('deviceApproved', { id: approvedKeyId.value }))

// revokeApproved is that undo: one click, because the person who just
// approved a login they did not start is taking it back before the machine
// uses it.
async function revokeApproved() {
  const id = approvedKeyId.value
  if (!id || busy.value.size || !can('devicekeys:revoke')) return
  busy.value.add(id)
  try {
    await api.revokeMyDeviceKey(id)
    approvedKeyId.value = ''
    report(msg('deviceApprovedRevoked', { id }))
    await loadDevices()
  } catch (e) {
    report(requestError(e), 'error')
  } finally {
    busy.value.delete(id)
  }
}

// CN-042: each of the three lists pages on its own.
const devicesPaged = usePagedList(keys, readDevices, async (cursor) => {
  const body = await api.myDeviceKeys({ cursor })
  return { items: body.device_keys, next: body.next_cursor }
}, (k) => k.id)
const apiPaged = usePagedList(apiKeys, readAPI, async (cursor) => {
  const body = await api.myApiKeys({ cursor })
  return { items: body.api_keys, next: body.next_cursor }
}, (k) => k.id)
const identitiesPaged = usePagedList(identities, readIdentities, async (cursor) => {
  const body = await api.myIdentities({ cursor })
  return { items: body.identities, next: body.next_cursor }
}, (i) => i.id)

async function loadDevices() {
  if (!can('devicekeys:read')) return
  await devicesPaged.load()
}

async function loadAPI() {
  if (!can('apikeys:read')) return
  await apiPaged.load()
}
async function loadIdentities() {
  await identitiesPaged.load()
}
async function load() {
  await Promise.all([loadDevices(), loadAPI(), loadIdentities()])
}

async function revokeKey(key: DeviceKey) {
  if (devicesRefreshing.value || busy.value.size || !can('devicekeys:revoke')) return
  const label = key.label || key.hostname || key.id
  busy.value.add(key.id)
  try {
    if (!(await ask({ message: msg('confirmRevokeKey', { label }), confirmLabel: msg('revoke'), danger: true }))) return
    await api.revokeMyDeviceKey(key.id)
    key.revoked_at = new Date().toISOString()
    if (key.id === approvedKeyId.value) approvedKeyId.value = ''
    report(msg('revoked', { label }))
    await loadDevices()
  } catch (e) {
    report(requestError(e), 'error')
  } finally {
    busy.value.delete(key.id)
  }
}

async function createKey() {
  const label = newLabel.value.trim()
  if (!label || apiRefreshing.value || busy.value.size || newSecret.value || !hasPermission('apikeys:create')) return
  busy.value.add('new')
  try {
    const res = await api.createApiKey(label)
    newSecret.value = res.secret
    copied.value = false
    copyFeedback.value = ''
    newLabel.value = ''
    report(msg('apiKeyCreated', { label }))
    requestAnimationFrame(() => secretHeading.value?.focus())
    await loadAPI()
  } catch (e) {
    report(requestError(e), 'error')
  } finally {
    busy.value.delete('new')
  }
}

async function copySecret() {
  if (!newSecret.value) return
  try {
    await navigator.clipboard.writeText(newSecret.value)
    copied.value = true
    copyFeedback.value = msg('uxCopied')
  } catch {
    copyFeedback.value = msg('uxCopyFailed')
  }
}
async function dismissSecret() {
  newSecret.value = ''
  copyFeedback.value = ''
  copied.value = false
  await nextTick()
  newKeyInput.value?.focus({ preventScroll: true })
}
onBeforeRouteLeave(async () => !newSecret.value || await ask({ message: msg('uxSecretDismissConfirm'), confirmLabel: msg('uxSecretSaved') }))

async function revokeApiKey(key: ApiKey) {
  if (apiRefreshing.value || busy.value.size || !can('apikeys:revoke')) return
  const label = key.label || key.id
  busy.value.add(key.id)
  try {
    if (!(await ask({ message: msg('confirmRevokeKey', { label }), confirmLabel: msg('revoke'), danger: true }))) return
    await api.revokeMyApiKey(key.id)
    key.revoked_at = new Date().toISOString()
    report(msg('revoked', { label }))
    await loadAPI()
  } catch (e) {
    report(requestError(e), 'error')
  } finally {
    busy.value.delete(key.id)
  }
}

async function unlink(identity: ExternalIdentity) {
  if (identitiesRefreshing.value || busy.value.size || !hasPermission('identities:bind')) return
  busy.value.add(identity.id)
  try {
    const label = api.signInLabel(identity)
    if (!(await ask({ message: msg('uxUnlinkConfirm', { subject: label }), confirmLabel: msg('unlink'), danger: true }))) return
    await api.unbindIdentity(identity.id)
    identities.value = identities.value.filter((item) => item.id !== identity.id)
    report(msg('identityUnlinked', { subject: label }))
    await loadIdentities()
  } catch (e) {
    report(requestError(e), 'error')
  } finally {
    busy.value.delete(identity.id)
  }
}

onMounted(() => { void load() })
</script>

<template>
  <!-- One heading for the page, then a section each. There used to be three
       h1 elements here, which tells a screen reader this is three documents
       stacked on top of one another. -->
  <PageHeader :title="t('navCredentials')">
    <template #actions><button :disabled="devicesRefreshing || apiRefreshing || identitiesRefreshing || busy.size > 0" @click="load">{{ t('refresh') }}</button></template>
  </PageHeader>

  <Notice :message="notice" :kind="noticeKind" @dismiss="notice = ''" />

  <!-- AUTH-027: undo, the moment the approval lands. -->
  <div v-if="approvedKeyId && can('devicekeys:revoke')" class="undo" role="group" :aria-label="t('deviceApprovedRevoke')">
    <p>{{ t('deviceApprovedNotYou') }}</p>
    <button class="danger" :disabled="busy.size > 0" :aria-busy="busy.has(approvedKeyId)" @click="revokeApproved">
      {{ busy.has(approvedKeyId) ? t('revoking') : t('deviceApprovedRevoke') }}
    </button>
  </div>

  <div v-if="newSecret" class="qalum-frame qalum-frame--quiet secret" role="region" aria-labelledby="new-secret-title">
    <div class="qalum-frame__inner secret__glass">
      <h2 id="new-secret-title" ref="secretHeading" tabindex="-1">{{ t('apiKeyShownOnce') }}</h2>
      <code>{{ newSecret }}</code>
      <div class="actions">
        <button @click="copySecret">{{ copied ? t('uxCopied') : t('uxCopySecret') }}</button>
        <button @click="dismissSecret">{{ t('uxSecretSaved') }}</button>
      </div>
      <Notice :message="copyFeedback" @dismiss="copyFeedback = ''" />
    </div>
  </div>

  <TabBar :tabs="credentialTabs" :active="credentialTab" :label="t('uiCredentialTabs')" id-prefix="credential-tab" panel="credential-panel" @select="selectCredential" />
  <div id="credential-panel" class="sections credential-panel" role="tabpanel" :aria-labelledby="'credential-tab-' + credentialTab">
    <section v-if="can('devicekeys:read')" v-show="credentialTab === 'devices'" aria-labelledby="h-device-keys">
      <h2 id="h-device-keys">{{ t('myDeviceKeys') }}</h2>
      <p class="muted">{{ t('myDeviceKeysIntro') }}</p>

      <!-- AUTH-026 is a personal setting (DESIGN.qalum-settings.md); it is
           changed on the settings page, which this points to. -->
      <InfoNote tone="quiet" :title="t('deviceLoginConfirmTitle')">
        {{ t('deviceLoginConfirmHelp') }}
        <RouterLink :to="{ name: 'settings', params: { scope: 'personal', page: 'security' } }">{{ t('settingsPage_security') }}</RouterLink>
      </InfoNote>

      <Notice :message="devicesError" kind="error" :retry="!devicesRefreshing" @dismiss="devicesError = ''" @retry="loadDevices" />
      <p v-if="devicesStale" class="muted text-sm" role="status">{{ t('uxStale') }}</p>
      <p v-if="devicesLoading" class="empty">{{ t('loading') }}</p>
      <DeviceTable
        v-else-if="devicesLoaded"
        :keys="keys"
        :empty="t('myDeviceKeysNone')"
        :busy="busyId"
        :disabled="devicesRefreshing || busy.size > 0"
        :readonly="!can('devicekeys:revoke')"
        @revoke="revokeKey"
      />
      <LoadMore v-if="devicesLoaded" :cursor="devicesPaged.cursor.value" :loading="devicesPaged.loadingMore.value" :disabled="devicesRefreshing || busy.size > 0" @more="devicesPaged.loadMore" />
    </section>

    <section v-if="can('apikeys:read') || hasPermission('apikeys:create')" v-show="credentialTab === 'api'" aria-labelledby="h-api-keys">
      <h2 id="h-api-keys">{{ t('myApiKeys') }}</h2>
      <p class="muted">{{ t('myApiKeysIntro') }}</p>

      <form v-if="hasPermission('apikeys:create')" class="newkey" @submit.prevent="createKey">
        <label class="field">
          <span>{{ t('apiKeyLabel') }}</span>
          <input ref="newKeyInput" v-model="newLabel" type="text" required />
        </label>
        <button class="primary" type="submit" :disabled="apiRefreshing || busy.size > 0 || !!newSecret || !newLabel.trim()" :aria-busy="busy.has('new')">{{ busy.has('new') ? t('uxWorking') : t('apiKeyCreate') }}</button>
      </form>

      <Notice :message="apiError" kind="error" :retry="!apiRefreshing" @dismiss="apiError = ''" @retry="loadAPI" />
      <p v-if="apiStale" class="muted text-sm" role="status">{{ t('uxStale') }}</p>
      <p v-if="can('apikeys:read') && apiLoading" class="empty">{{ t('loading') }}</p>
      <ApiKeyTable
        v-else-if="apiLoaded"
        :keys="apiKeys"
        :empty="t('myApiKeysNone')"
        :busy="busyId"
        :disabled="apiRefreshing || busy.size > 0"
        :readonly="!can('apikeys:revoke')"
        @revoke="revokeApiKey"
      />
      <LoadMore v-if="apiLoaded" :cursor="apiPaged.cursor.value" :loading="apiPaged.loadingMore.value" :disabled="apiRefreshing || busy.size > 0" @more="apiPaged.loadMore" />
    </section>

    <section v-show="credentialTab === 'identities'" aria-labelledby="h-identities">
      <h2 id="h-identities">{{ t('myIdentities') }}</h2>
      <p class="muted">{{ t('myIdentitiesIntro') }}</p>

      <Notice :message="identitiesError" kind="error" :retry="!identitiesRefreshing" @dismiss="identitiesError = ''" @retry="loadIdentities" />
      <p v-if="identitiesStale" class="muted text-sm" role="status">{{ t('uxStale') }}</p>
      <p v-if="identitiesLoading" class="empty">{{ t('loading') }}</p>
      <p v-else-if="identitiesLoaded && !identities.length" class="empty">{{ t('myIdentitiesNone') }}</p>
      <template v-else-if="identitiesLoaded">
        <p v-if="onlySignIn" class="muted text-sm">{{ t('identityOnlySignIn') }}</p>
        <div class="table-scroll" tabindex="0" role="region" :aria-label="t('myIdentities')">
          <table class="table table--compact">
            <caption class="sr-only">{{ t('myIdentities') }}</caption>
            <tbody>
              <tr v-for="i in identities" :key="i.id">
                <td>
                  <strong :title="i.subject">{{ shortSubject(i.subject) }}</strong>
                  <span class="cell-sub" :title="i.issuer">{{ api.signInSource(i) }}</span>
                </td>
                <td>{{ i.email }}</td>
                <td>
                  <div class="actions">
                    <button v-if="hasPermission('identities:bind') && !onlySignIn" class="danger" :disabled="identitiesRefreshing || busy.size > 0" :aria-busy="busy.has(i.id)" @click="unlink(i)">{{ t('unlink') }}</button>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </template>
      <LoadMore v-if="identitiesLoaded" :cursor="identitiesPaged.cursor.value" :loading="identitiesPaged.loadingMore.value" :disabled="identitiesRefreshing || busy.size > 0" @more="identitiesPaged.loadMore" />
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

.newkey {
  display: flex;
  gap: var(--space-3);
  align-items: end;
  flex-wrap: wrap;
  margin-block: var(--space-3);
}

.newkey .field {
  max-width: 18rem;
  flex: 1;
}

.secret {
  margin-block: var(--space-3);
}

.undo {
  margin-bottom: var(--space-4);
  padding: var(--space-3);
  border-left: 3px solid var(--c-danger);
  background: var(--c-surface);
}

.undo button {
  margin-top: var(--space-2);
}

.secret__glass {
  padding: var(--space-4);
}

.secret code {
  display: block;
  word-break: break-all;
  margin: var(--space-2) 0;
  font-size: var(--text-base);
}

</style>
