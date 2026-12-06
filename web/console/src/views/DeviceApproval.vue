<script setup lang="ts">
// DeviceApproval is where a `qalum login` finishes (AUTH-023).
//
// The URL the CLI printed lands here carrying a handle. This screen shows the
// registration behind that handle -- hostname and key fingerprint -- and the
// person says yes or no. The fingerprint is how they check it is the key their
// machine printed.
//
// Only that one registration is shown. The handle is the only thing tying a
// pending key to the person at its machine, and it is also what approves it,
// so a list of everyone's pending keys would hand each signed-in user every
// stranger's machine to approve or reject.
//
// Phishing is the case the screen cannot rule out -- somebody else runs login
// and sends the link -- so it says what it can (AUTH-025): which account the
// machine will be bound to, where the login came from, and, when that is not
// where the viewer is, that they should reject it. An account that asks for a
// confirmation code (AUTH-026) gets one here, to type into the terminal; and
// once a key exists the person is taken to their credentials, which offer to
// revoke it on the spot (AUTH-027).
//
// It also carries the manual path of AUTH-014, for a machine that can neither
// open a browser nor copy a URL out of one.
//
// Approving and pasting both make a key, so both need devicekeys:create. An
// account without it is told so instead of being offered a button the server
// will refuse; it can still reject, which makes nothing.

import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import * as api from '../api'
import { ApiError } from '../api'
import type { PendingDevice } from '../api'
import { stamp } from '../format'
import { msg, t } from '../i18n'
import type { Deferred } from '../i18n'
import Notice from '../components/Notice.vue'
import PageHeader from '../components/PageHeader.vue'
import { hasPermission, requestError, useRequestState } from '../requestState'
import { principal, signOut } from '../session'

const route = useRoute()
const router = useRouter()

const pending = ref<PendingDevice[]>([])
const { loading, refreshing, loaded, failed, stale, error, run } = useRequestState()
const busy = ref(new Set<string>())
const notice = ref<Deferred | string>('')
const noticeKind = ref<'ok' | 'error'>('ok')
// Why nothing is shown: no link, a link to nothing, or a decision just made.
const emptyReason = ref<'deviceApprovalNoLink' | 'deviceApprovalGone' | 'deviceApprovalEmpty'>('deviceApprovalNoLink')
// The code an approval produced, shown once (AUTH-026).
const issued = ref<{ handle: string; code: string; expiresAt: string; fingerprint: string } | null>(null)

// The name a person recognises, falling back to what identifies the account:
// an external account has no subject on the principal (AUTH-041).
const accountName = computed(() => {
  const p = principal.value
  return p?.display_name || p?.email || p?.subject || p?.id || ''
})

function report(message: Deferred | string, kind: 'ok' | 'error' = 'ok') {
  notice.value = message
  noticeKind.value = kind
}

// A difference between the two addresses is real: they come from the same
// resolver. Sameness is not, so it is never presented as reassurance.
function fromElsewhere(d: PendingDevice): boolean {
  return !!d.client_address && !!d.viewer_address && d.client_address !== d.viewer_address
}

// The handle from the login URL.
const handle = computed(() => String(route.query.handle ?? ''))

const manualKey = ref('')
const manualHost = ref('')

// showApprovedKey ends this page's job: the key now lives in the person's
// credentials, and that page makes the revoke-now offer of AUTH-027. The id
// travels in history state rather than the URL, so a link cannot make that
// page announce an approval nobody made.
function showApprovedKey(id: string) {
  void router.replace({ name: 'credentials', state: { approvedKey: id } })
}

async function load() {
  await run(async () => {
    if (!handle.value) {
      pending.value = []
      emptyReason.value = 'deviceApprovalNoLink'
      return
    }
    try {
      pending.value = [(await api.pendingDevice(handle.value)).pending]
    } catch (e) {
      // Unknown, expired and already decided all answer 404: a settled
      // state, not a failure to retry.
      if (!(e instanceof ApiError && e.status === 404)) throw e
      pending.value = []
      emptyReason.value = 'deviceApprovalGone'
    }
  })
}

async function decide(device: PendingDevice, approved: boolean) {
  if (refreshing.value || busy.value.has(device.handle)) return
  if (approved && !hasPermission('devicekeys:create')) return
  busy.value.add(device.handle)
  try {
    if (approved) {
      const res = await api.approveDevice(device.handle)
      if (res.confirmation_code) {
        issued.value = { handle: device.handle, code: res.confirmation_code, expiresAt: res.expires_at, fingerprint: device.fingerprint }
        notice.value = ''
        watchIssued()
      } else if (res.device_key) {
        showApprovedKey(res.device_key.id)
      }
    } else {
      await api.rejectDevice(device.handle)
      report(msg(device.status === 'awaiting_confirmation' ? 'deviceApprovalCancelled' : 'deviceRejected'))
    }
    // Decided is final, so there is nothing to reload.
    pending.value = []
    emptyReason.value = 'deviceApprovalEmpty'
  } catch (e) {
    report(requestError(e), 'error')
  } finally {
    busy.value.delete(device.handle)
  }
}

// watchIssued follows an issued code to its end. Once the CLI has typed it the
// registration is gone from the pending view; the key it became is found by
// its fingerprint, so this path too ends in the revoke-now offer of AUTH-027.
// A registration that ended without a key says so.
let watcher: ReturnType<typeof setInterval> | undefined
function stopWatching() {
  if (watcher !== undefined) clearInterval(watcher)
  watcher = undefined
}
function watchIssued() {
  stopWatching()
  watcher = setInterval(async () => {
    const current = issued.value
    if (!current) return stopWatching()
    try {
      await api.pendingDevice(current.handle)
      return // still waiting for the code
    } catch (e) {
      if (!(e instanceof ApiError && e.status === 404)) return // try again next tick
    }
    stopWatching()
    issued.value = null
    try {
      const key = (await api.myDeviceKeys()).device_keys.find((k) => k.fingerprint === current.fingerprint && !k.revoked_at)
      if (key) {
        showApprovedKey(key.id)
        return
      }
    } catch { /* fall through to the neutral ending */ }
    report(msg('deviceApprovalEnded'))
  }, 3000)
}
onUnmounted(stopWatching)

// cancelIssued withdraws an approval whose code has not been typed yet.
async function cancelIssued() {
  const current = issued.value
  if (!current || busy.value.has(current.handle)) return
  busy.value.add(current.handle)
  try {
    await api.rejectDevice(current.handle)
    stopWatching()
    issued.value = null
    report(msg('deviceApprovalCancelled'))
  } catch (e) {
    report(requestError(e), 'error')
  } finally {
    busy.value.delete(current.handle)
  }
}

async function switchAccount() {
  // Signing out leaves the URL as it is, so the sign-in that follows comes
  // back to this registration.
  await signOut()
}

async function registerManually() {
  if (busy.value.has('manual') || !manualKey.value.trim() || !hasPermission('devicekeys:create')) return
  busy.value.add('manual')
  try {
    const res = await api.registerDeviceManually({ public_key: manualKey.value.trim(), hostname: manualHost.value.trim() })
    report(msg('deviceApproved', { id: res.device_key.id }))
    manualKey.value = ''
    manualHost.value = ''
  } catch (e) {
    report(requestError(e), 'error')
  } finally {
    busy.value.delete('manual')
  }
}

onMounted(load)
</script>

<template>
  <PageHeader :title="t('deviceApprovalTitle')" :sub="t('deviceApprovalIntro')">
    <template #actions><button :disabled="refreshing || busy.size > 0" @click="load">{{ t('refresh') }}</button></template>
  </PageHeader>

  <Notice :message="notice" :kind="noticeKind" @dismiss="notice = ''" />

  <!-- AUTH-026: the code, once, with a way to call the whole thing off. -->
  <section v-if="issued" class="qalum-frame code" aria-labelledby="h-confirmation-code">
    <div class="qalum-frame__inner code__glass">
      <h2 id="h-confirmation-code">{{ t('deviceApprovalCodeTitle') }}</h2>
      <p class="code__value" data-testid="confirmation-code">{{ issued.code }}</p>
      <p>{{ t('deviceApprovalCodeIntro') }}</p>
      <p class="muted text-sm">{{ t('deviceApprovalCodeOnce') }} {{ t('deviceExpires', { at: stamp(issued.expiresAt) }) }}</p>
      <button class="danger" :disabled="busy.has(issued.handle)" :aria-busy="busy.has(issued.handle)" @click="cancelIssued">
        {{ busy.has(issued.handle) ? t('uxWorking') : t('deviceApprovalCancel') }}
      </button>
    </div>
  </section>

  <Notice :message="error" kind="error" :retry="failed && !refreshing" @dismiss="error = ''" @retry="load" />
  <p v-if="stale" class="muted text-sm" role="status">{{ t('uxStale') }}</p>

  <p v-if="loading" class="empty">{{ t('loading') }}</p>

  <div v-else-if="loaded && !pending.length && !issued" class="qalum-frame qalum-frame--quiet">
    <div class="qalum-frame__inner nothing__glass">
      <p class="muted">{{ t(emptyReason) }}</p>
    </div>
  </div>

  <!-- While a code is shown, its own panel is the one place to act on it; the
       pending card from a refresh would offer a second cancel button. -->
  <ul v-else-if="loaded && pending.length && !issued" class="cards">
    <li
      v-for="d in pending"
      :key="d.handle"
      class="qalum-frame qalum-frame--quiet card"
    >
     <div class="qalum-frame__inner card__glass">
      <div class="card__head">
        <strong>{{ d.hostname || t('deviceUnnamed') }}</strong>
        <!-- The label is what the operator typed at `qalum login --label`,
             and it is the only thing that separates two machines with the
             same hostname. Showing the hostname alone made that choice
             invisible at the one moment it matters. -->
        <span v-if="d.label" class="muted">{{ d.label }}</span>
      </div>
      <!-- AUTH-015: the fingerprint identifies the key, because the public
           half is the only thing the server holds. -->
      <code class="fp card__fp">{{ d.fingerprint }}</code>
      <p v-if="d.client_address" class="text-sm">{{ t('deviceApprovalOrigin', { addr: d.client_address, at: stamp(d.created_at) }) }}</p>
      <p v-if="fromElsewhere(d)" class="card__warning" role="alert">
        {{ t('deviceApprovalOriginMismatch', { addr: d.client_address ?? '', viewer: d.viewer_address ?? '' }) }}
      </p>
      <template v-if="d.status === 'awaiting_confirmation'">
        <p>{{ t('deviceApprovalAwaiting') }}</p>
      </template>
      <template v-else>
        <p class="card__account">
          {{ t('deviceApprovalAccount', { name: accountName }) }}
          <button type="button" @click="switchAccount">{{ t('deviceApprovalSwitchAccount') }}</button>
        </p>
        <p v-if="!hasPermission('devicekeys:create')" class="card__warning" role="status" data-testid="approval-not-permitted">{{ t('deviceApprovalNotPermitted') }}</p>
        <p v-else-if="d.confirmation_required" class="muted text-sm">{{ t('deviceApprovalWillAskCode') }}</p>
      </template>
      <div class="muted text-sm">{{ t('deviceExpires', { at: stamp(d.expires_at) }) }}</div>
      <div class="card__actions">
        <template v-if="d.status === 'awaiting_confirmation'">
          <button class="danger" :disabled="refreshing || busy.has(d.handle)" :aria-busy="busy.has(d.handle)" @click="decide(d, false)">{{ busy.has(d.handle) ? t('uxWorking') : t('deviceApprovalCancel') }}</button>
        </template>
        <template v-else>
          <button v-if="hasPermission('devicekeys:create')" class="primary" :disabled="refreshing || busy.has(d.handle)" :aria-busy="busy.has(d.handle)" @click="decide(d, true)">{{ busy.has(d.handle) ? t('uxWorking') : t('approve') }}</button>
          <button class="danger" :disabled="refreshing || busy.has(d.handle)" :aria-busy="busy.has(d.handle)" @click="decide(d, false)">{{ t('reject') }}</button>
        </template>
      </div>
     </div>
    </li>
  </ul>

  <details v-if="hasPermission('devicekeys:create')" class="manual">
    <summary>{{ t('deviceManualTitle') }}</summary>
    <p class="muted">{{ t('deviceManualIntro') }}</p>
    <!-- Explicit for/id rather than a wrapping label, because the control is
         a textarea whose own label would otherwise be read as part of it. -->
    <div class="field">
      <label class="field-label" for="manual-key">{{ t('devicePublicKey') }}</label>
      <textarea id="manual-key" v-model="manualKey" rows="3" spellcheck="false"></textarea>
    </div>
    <div class="field">
      <label class="field-label" for="manual-host">{{ t('deviceHostname') }}</label>
      <input id="manual-host" v-model="manualHost" type="text" />
    </div>
    <button :disabled="!manualKey.trim() || busy.has('manual')" @click="registerManually">{{ busy.has('manual') ? t('uxWorking') : t('deviceRegister') }}</button>
  </details>
</template>

<style scoped>
.nothing__glass {
  padding: var(--space-7) var(--space-5);
  text-align: center;
}

.cards {
  display: grid;
  gap: var(--space-3);
}

.card__glass {
  padding: var(--space-4);
}

.card__head {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--space-2);
}

.card__fp {
  display: block;
  margin: var(--space-2) 0;
  color: var(--c-text-muted);
}

.card__actions {
  margin-top: var(--space-3);
  display: flex;
  gap: var(--space-2);
}

.manual {
  margin-top: var(--space-6);
  border-top: 1px solid var(--c-line);
  padding-top: var(--space-4);
}

.manual summary {
  cursor: pointer;
}

.manual .field {
  margin: var(--space-3) 0;
  max-width: 34rem;
}

.card__account {
  margin: var(--space-2) 0;
}

/* A difference between where the login ran and where the viewer is: said
   plainly, in the danger colour, because the action it asks for is reject. */
.card__warning {
  margin: var(--space-2) 0;
  padding: var(--space-2) var(--space-3);
  border-left: 3px solid var(--c-danger);
  background: color-mix(in srgb, var(--c-danger) 10%, transparent);
  color: var(--c-text);
}

.code {
  margin-bottom: var(--space-4);
}

.code__glass {
  padding: var(--space-5);
}

.code__value {
  margin: var(--space-3) 0;
  font-family: var(--font-mono);
  font-size: 2rem;
  letter-spacing: 0.15em;
  color: var(--c-text-loud);
  overflow-wrap: anywhere;
}
</style>
