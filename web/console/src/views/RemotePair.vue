<script setup lang="ts">
// RemotePair is where `qalum remote on` sends its owner (RM-011): the
// confirm_url it printed, /console/remote/pair/<device_id>.
//
// The screen shows what the server knows about the machine -- its name, the
// device key the pairing was started with (label, hostname, fingerprint and
// where it registered from) and when -- so the owner can check it is the
// machine in front of them, and asks for the code the CLI printed.
//
// Pairing lets this console open services on that machine, so confirming
// re-authenticates: the account password when there is one; without one (an
// OIDC-only account) the session must be recent, and a stale one is told to
// sign out and back in. Signing out keeps this URL, so the sign-in that
// follows comes straight back here -- the same as for a device approval.
//
// The route has no permission of its own (see router.ts): a visitor who is not
// signed in sees the login page in its place and returns to it.
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import * as api from '../api'
import { ApiError } from '../api'
import type { RemotePairing } from '../api'
import Notice from '../components/Notice.vue'
import PageHeader from '../components/PageHeader.vue'
import { stamp } from '../format'
import { msg, render, t } from '../i18n'
import type { Deferred } from '../i18n'
import { hasPermission, requestError, useRequestState } from '../requestState'
import { principal, signOut } from '../session'

const route = useRoute()
const deviceId = computed(() => String(route.params.id ?? ''))
const pairing = ref<RemotePairing | null>(null)
const missing = ref(false)
const { loading, refreshing, loaded, failed, stale, error, run } = useRequestState()

const code = ref('')
const password = ref('')
const busy = ref(false)
const formError = ref<Deferred | string>('')
// The server said this session is too old to confirm with (403
// reauth_required), whatever reauth_ok said when the page was read.
const reauthRequired = ref(false)
// Confirmed from this page, as opposed to found already active.
const confirmed = ref(false)
const codeInput = ref<HTMLInputElement | null>(null)
const passwordInput = ref<HTMLInputElement | null>(null)
const doneHeading = ref<HTMLElement | null>(null)

// RM-003: pairing is remote:enable's.
const mayUse = computed(() => hasPermission('remote:enable'))
const accountName = computed(() => {
  const p = principal.value
  return p?.display_name || p?.email || p?.subject || p?.id || ''
})
const deviceName = computed(() => pairing.value?.hostname || t('deviceUnnamed'))
/** Neither a password to ask for nor a session recent enough (RM-011). */
const needsReauth = computed(() => {
  const p = pairing.value
  return !!p && p.status === 'pending' && (reauthRequired.value || (!p.needs_password && !p.reauth_ok))
})

async function load() {
  if (!mayUse.value) return
  await run(async () => {
    try {
      pairing.value = (await api.remotePairing(deviceId.value)).pairing
      missing.value = false
    } catch (e) {
      // Unknown, and somebody else's, both answer 404: a settled state.
      if (!(e instanceof ApiError && e.status === 404)) throw e
      pairing.value = null
      missing.value = true
    }
  })
}

/** normalised is the code as the CLI printed it: upper case, dash in the
 * middle. A code typed without the dash, or in lower case, is still the
 * code. */
function normalised(value: string): string {
  const bare = value.replace(/[\s-]/g, '').toUpperCase()
  return bare.length === 8 ? `${bare.slice(0, 4)}-${bare.slice(4)}` : value.trim().toUpperCase()
}

async function focus(el: { value: HTMLElement | null }) {
  await nextTick()
  el.value?.focus()
}

async function confirm() {
  const p = pairing.value
  if (!p || busy.value || p.status !== 'pending' || needsReauth.value) return
  const value = normalised(code.value)
  if (!value || (p.needs_password && !password.value)) return
  busy.value = true
  formError.value = ''
  try {
    const body = p.needs_password ? { code: value, password: password.value } : { code: value }
    pairing.value = (await api.confirmRemotePairing(p.device_id, body)).pairing
    code.value = ''
    password.value = ''
    confirmed.value = true
    await focus(doneHeading)
  } catch (e) {
    await refused(e)
  } finally {
    busy.value = false
  }
}

async function refused(e: unknown) {
  if (e instanceof ApiError) {
    if (e.code === 'bad_code') {
      const left = Number(e.body?.attempts_left)
      formError.value = Number.isFinite(left) && e.body?.attempts_left !== undefined
        ? msg('remotePairBadCode', { count: left })
        : msg('remotePairCodeWrong')
      code.value = ''
      await focus(codeInput)
      return
    }
    if (e.code === 'wrong_password') {
      formError.value = msg('remotePairWrongPassword')
      password.value = ''
      await focus(passwordInput)
      return
    }
    if (e.code === 'reauth_required') {
      password.value = ''
      reauthRequired.value = true
      return
    }
    // Run out, revoked, or cancelled after too many wrong codes: final.
    if (e.status === 410) {
      password.value = ''
      if (pairing.value) {
        pairing.value = { ...pairing.value, status: e.code === 'pairing_revoked' ? 'revoked' : 'expired' }
      }
      return
    }
    // Already confirmed (e.g. in another tab): refresh the pairing or show it
    // as active instead of leaving a conflict error over the form.
    if (e.status === 409) {
      code.value = ''
      password.value = ''
      try {
        const latest = (await api.remotePairing(deviceId.value)).pairing
        pairing.value = latest.status === 'pending' ? { ...latest, status: 'active' } : latest
      } catch {
        if (pairing.value) pairing.value = { ...pairing.value, status: 'active' }
      }
      return
    }
    if (e.status === 404) {
      pairing.value = null
      missing.value = true
      return
    }
  }
  formError.value = requestError(e)
}

async function switchAccount() {
  // Signing out leaves the URL as it is, so the sign-in that follows comes
  // back to this pairing.
  await signOut()
}

onMounted(load)
// Another pairing link followed from this one reuses the page: start over.
// Leaving for another route can fire this with that route's params first.
watch(deviceId, (id) => {
  if (!id || route.name !== 'remote-pair') return
  code.value = ''
  password.value = ''
  formError.value = ''
  reauthRequired.value = false
  confirmed.value = false
  void load()
})
</script>

<template>
  <PageHeader :title="t('remotePairTitle')" :sub="t('remotePairIntro')" />

  <div v-if="!mayUse" class="qalum-frame qalum-frame--quiet">
    <div class="qalum-frame__inner pair">
      <p class="pair__warning" role="status">{{ t('remotePairNoPermission') }}</p>
      <button type="button" @click="switchAccount">{{ t('deviceApprovalSwitchAccount') }}</button>
    </div>
  </div>

  <template v-else>
    <Notice :message="error" kind="error" :retry="failed && !refreshing" @dismiss="error = ''" @retry="load" />
    <p v-if="stale" class="muted text-sm" role="status">{{ t('uxStale') }}</p>

    <p v-if="loading" class="empty">{{ t('loading') }}</p>

    <div v-else-if="loaded && missing" class="qalum-frame qalum-frame--quiet">
      <div class="qalum-frame__inner nothing__glass">
        <p class="muted" role="status">{{ t('remotePairNotFound') }}</p>
      </div>
    </div>

    <section v-else-if="loaded && pairing" class="qalum-frame qalum-frame--quiet" aria-labelledby="h-pair-device">
      <div class="qalum-frame__inner pair">
        <h2 id="h-pair-device" class="pair__name">{{ deviceName }}</h2>
        <dl class="facts">
          <div>
            <dt>{{ t('remotePairKeyLabel') }}</dt>
            <dd>{{ pairing.device_key.label || '-' }}</dd>
          </div>
          <div>
            <dt>{{ t('remotePairHostname') }}</dt>
            <dd>{{ pairing.device_key.hostname || '-' }}</dd>
          </div>
          <div class="facts__wide">
            <dt>{{ t('fingerprint') }}</dt>
            <dd><code class="fp" data-testid="pair-fingerprint">{{ pairing.device_key.fingerprint }}</code></dd>
          </div>
          <div>
            <dt>{{ t('registeredFrom') }}</dt>
            <dd>{{ pairing.device_key.registered_from || '-' }}</dd>
          </div>
          <div>
            <dt>{{ t('remotePairStarted') }}</dt>
            <dd>{{ stamp(pairing.created_at) }}</dd>
          </div>
          <div v-if="pairing.status === 'pending'">
            <dt>{{ t('remotePairExpires') }}</dt>
            <dd>{{ stamp(pairing.expires_at) }}</dd>
          </div>
        </dl>

        <div v-if="confirmed && pairing.status === 'active'" class="pair__outcome" role="status">
          <h3 ref="doneHeading" tabindex="-1">{{ t('remotePairDone', { device: deviceName }) }}</h3>
          <RouterLink :to="{ name: 'remote' }">{{ t('remotePairGoDevices') }}</RouterLink>
        </div>
        <div v-else-if="pairing.status === 'active'" class="pair__outcome" role="status">
          <p>{{ t('remotePairActive', { device: deviceName }) }}</p>
          <RouterLink :to="{ name: 'remote' }">{{ t('remotePairGoDevices') }}</RouterLink>
        </div>
        <p v-else-if="pairing.status === 'expired'" class="pair__warning" role="status">{{ t('remotePairExpired') }}</p>
        <p v-else-if="pairing.status === 'revoked'" class="pair__warning" role="status">{{ t('remotePairRevoked') }}</p>
        <div v-else-if="needsReauth" class="pair__outcome">
          <p class="pair__warning" role="status">{{ t('remotePairReauth') }}</p>
          <button type="button" class="primary" @click="switchAccount">{{ t('remotePairSignOut') }}</button>
        </div>

        <form v-else class="pair__form" @submit.prevent="confirm">
          <p class="pair__account">
            {{ t('remotePairAccount', { name: accountName }) }}
            <button type="button" @click="switchAccount">{{ t('deviceApprovalSwitchAccount') }}</button>
          </p>
          <div class="field">
            <label class="field-label" for="pair-code">{{ t('remotePairCode') }}</label>
            <input
              id="pair-code"
              ref="codeInput"
              v-model="code"
              type="text"
              autocomplete="off"
              autocapitalize="characters"
              spellcheck="false"
              maxlength="16"
              required
              aria-describedby="pair-code-help"
            />
            <small id="pair-code-help" class="muted">{{ t('remotePairCodeHelp') }}</small>
          </div>
          <div v-if="pairing.needs_password" class="field">
            <label class="field-label" for="pair-password">{{ t('remotePairPassword') }}</label>
            <input
              id="pair-password"
              ref="passwordInput"
              v-model="password"
              type="password"
              autocomplete="current-password"
              required
              aria-describedby="pair-password-help"
            />
            <small id="pair-password-help" class="muted">{{ t('remotePairPasswordHelp') }}</small>
          </div>
          <p v-if="formError" class="field-error" role="alert">{{ render(formError) }}</p>
          <div>
            <button
              class="primary"
              type="submit"
              :disabled="busy || !code.trim() || (pairing.needs_password && !password)"
              :aria-busy="busy"
            >{{ busy ? t('remotePairConfirming') : t('remotePairConfirm') }}</button>
          </div>
        </form>
      </div>
    </section>
  </template>
</template>

<style scoped>
.nothing__glass {
  padding: var(--space-7) var(--space-5);
  text-align: center;
}

.pair {
  padding: var(--space-5);
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  align-items: flex-start;
}

.pair > * {
  max-width: 100%;
}

.pair__name {
  overflow-wrap: anywhere;
}

.facts {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 13rem), 1fr));
  gap: var(--space-3) var(--space-5);
  width: 100%;
}

.facts__wide {
  grid-column: 1 / -1;
}

.facts dt {
  color: var(--c-text-muted);
  font-size: var(--text-sm);
}

.facts dd {
  margin: 0;
  overflow-wrap: anywhere;
}

.pair__form {
  display: grid;
  gap: var(--space-3);
  width: min(100%, 26rem);
}

.pair__account {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
}

.pair__outcome {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: var(--space-2);
}

.pair__outcome h3:focus {
  outline: none;
}

/* Said plainly, in the danger colour, like the device approval's warnings:
   the action it asks for is to stop or start over. */
.pair__warning {
  padding: var(--space-2) var(--space-3);
  border-left: 3px solid var(--c-danger);
  background: color-mix(in srgb, var(--c-danger) 10%, transparent);
  color: var(--c-text);
  overflow-wrap: anywhere;
}
</style>
