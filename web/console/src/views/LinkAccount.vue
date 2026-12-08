<script setup lang="ts">
// LinkAccount is the branch AUTH-050 opens: a sign-in that resolves to nobody.
//
// Two paths, and the user picks. Create a new account, where the deployment
// allows it (AUTH-052); or claim an account they already have by proving it
// with its password (AUTH-051). The second works in every registration mode,
// because it makes no new user and the password is self-authorisation.
//
// The shape follows standard OIDC link-account flows: come back
// from the provider onto a page that says the sign-in is not recognised, with
// a form to claim an existing account and, where it is allowed, a button to
// make a new one.

import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import * as api from '../api'
import { shortSubject } from '../format'
import { msg, t } from '../i18n'
import type { Deferred } from '../i18n'
import { load as loadSession } from '../session'
import Notice from '../components/Notice.vue'
import PageHeader from '../components/PageHeader.vue'

const router = useRouter()

// The pending sign-in comes from the server, not the URL. It used to be read
// from query parameters, which meant two things: the issuer and subject sat in
// every access log, and anyone who opened this address directly got a sentence
// with two holes in it above a form that could not work.
const signIn = ref<api.PendingSignIn | null>(null)
const loading = ref(true)
const loadError = ref<Deferred | string>('')

// The sentence names the provider the person just clicked and a shortened
// subject (often a 64-character hash); the full values are in its title.
const issuer = computed(() => signIn.value?.provider || signIn.value?.issuer || '')
const subject = computed(() => shortSubject(signIn.value?.subject ?? ''))
const fullIdentity = computed(() => signIn.value ? `${signIn.value.subject} · ${signIn.value.issuer}` : '')
// The server says whether the create branch is open, so the page does not
// offer a button that always fails.
const canCreate = computed(() => signIn.value?.can_create === true)
// Hide the password bind form when the deployment has local accounts disabled.
const canBind = computed(() => signIn.value?.local_accounts !== false)

async function fetchSignIn() {
  loading.value = true
  loadError.value = ''
  try {
    signIn.value = await api.pendingSignIn()
  } catch (e) {
    if (e instanceof api.ApiError && e.status === 404) signIn.value = null
    else loadError.value = e instanceof api.ApiError ? e.message : msg('errorUnreachable')
  } finally {
    loading.value = false
  }
}
onMounted(fetchSignIn)

const username = ref('')
const password = ref('')
const busy = ref(false)
const error = ref<Deferred | string>('')
const pending = ref<Deferred | string>('')

async function createAccount() {
  if (busy.value || pending.value || !canCreate.value) return
  busy.value = true
  error.value = ''
  pending.value = ''
  try {
    const res = await api.createAccountFromSignIn()
    if (res.status === 'pending_approval') {
      // AUTH-054: the account exists so an administrator has something to act
      // on. Saying it failed would be wrong -- it did not.
      // AUTH-054. The translated string wins: the server sends one sentence,
      // in English, and preferring it put an English line across a Chinese
      // page at the one moment the user is being told to go and wait.
      pending.value = msg('linkPendingApproval')
      return
    }
    await loadSession()
    // AUTH-028: back to the page the sign-in started from, if it named one.
    await router.push(res.return_to || '/mine')
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    busy.value = false
  }
}

async function bindExisting() {
  if (busy.value || pending.value || !canBind.value) return
  busy.value = true
  error.value = ''
  try {
    const res = await api.bindSignInToAccount(username.value, password.value)
    await loadSession()
    await router.push(res.return_to || '/mine')
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <section class="link">
    <PageHeader :title="t(!loading && !loadError && !signIn ? 'linkNoneTitle' : 'linkTitle')" />
    <p v-if="loading" class="empty" role="status">{{ t('loading') }}</p>

    <template v-else-if="loadError">
      <Notice :message="loadError" kind="error" retry :dismissible="false" @retry="fetchSignIn" />
    </template>

    <template v-else-if="!signIn">
      <p class="muted">{{ t('linkNoneIntro') }}</p>
      <RouterLink to="/mine">{{ t('linkNoneAction') }}</RouterLink>
    </template>

    <template v-else>
      <p class="muted link__intro" :title="fullIdentity">{{ t('linkIntro', { subject, issuer }) }}</p>

      <Notice :message="error" kind="error" @dismiss="error = ''" />
      <Notice :message="pending" kind="ok" @dismiss="pending = ''" />

      <template v-if="!pending">
        <div v-if="canBind" class="choice">
          <h2>{{ t('linkBindTitle') }}</h2>
          <p class="muted">{{ t('linkBindIntro') }}</p>
          <form class="choice__form" @submit.prevent="bindExisting">
            <label class="field">
              <span>{{ t('username') }}</span>
              <input v-model="username" type="text" autocomplete="username" required />
            </label>
            <label class="field">
              <span>{{ t('password') }}</span>
              <input v-model="password" type="password" autocomplete="current-password" required />
            </label>
            <button class="primary" type="submit" :disabled="busy" :aria-busy="busy">{{ busy ? t('uxWorking') : t('linkBindAction') }}</button>
          </form>
        </div>

        <div class="choice">
          <h2>{{ t('linkCreateTitle') }}</h2>
          <p class="muted">{{ canCreate ? t('linkCreateIntro') : t('linkCreateDisabled') }}</p>
          <button v-if="canCreate" :disabled="busy" :aria-busy="busy" @click="createAccount">
            {{ busy ? t('uxWorking') : t('linkCreateAction') }}
          </button>
        </div>
      </template>
    </template>
  </section>
</template>

<style scoped>
.link {
  max-width: 48rem;
  margin: 0 auto 2rem;
  padding: 0 1.75rem 1.75rem;
  background: var(--c-surface);
  border: 1px solid var(--c-line);
  border-radius: var(--radius-3);
  overflow: hidden;
}

.link__intro {
  margin-block: var(--space-2) var(--space-4);
  overflow-wrap: anywhere;
}

.choice {
  border: 1px solid var(--c-line);
  background: var(--c-surface);
  border-radius: var(--radius-2);
  padding: var(--space-4);
  margin-top: var(--space-4);
}

.choice h2 {
  margin-bottom: var(--space-1);
}

.choice__form {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  margin-top: var(--space-3);
}

.choice__form button {
  align-self: flex-start;
}
@media (max-width: 63.99rem) { .link { padding-inline: 1.25rem; margin-inline: 1.25rem; } }
@media (max-width: 30rem) { .link { padding-inline: 1rem; margin-inline: 1rem; } }
</style>
