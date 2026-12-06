<script setup lang="ts">
import { ref, watch } from 'vue'
import * as api from '../api'
import { ApiError } from '../api'
import Notice from '../components/Notice.vue'
import PageHeader from '../components/PageHeader.vue'
import { msg, t } from '../i18n'
import type { Deferred } from '../i18n'
import { requestError } from '../requestState'
import { hasPassword, principal, roles } from '../session'

// What an account changes about itself: the display name, and the password if
// it has one. Both go through /me, so nothing here needs a permission.

const notice = ref<Deferred | string>('')
const noticeKind = ref<'ok' | 'error'>('ok')
const busy = ref<'' | 'name' | 'password'>('')

function report(message: Deferred | string, kind: 'ok' | 'error' = 'ok') {
  notice.value = message
  noticeKind.value = kind
}

const name = ref(principal.value?.display_name ?? '')
// The principal arrives after a cold load; the field follows it until the
// person starts typing.
watch(() => principal.value?.display_name, (now, before) => {
  if (name.value === (before ?? '')) name.value = now ?? ''
})

async function saveName() {
  const wanted = name.value.trim()
  if (busy.value || !wanted) return
  busy.value = 'name'
  try {
    const body = await api.patchMe({ display_name: wanted })
    principal.value = body.principal
    name.value = body.principal.display_name
    report(msg('accountNameSaved', { name: body.principal.display_name }))
  } catch (e) {
    report(requestError(e), 'error')
  } finally {
    busy.value = ''
  }
}

const current = ref('')
const next = ref('')
const again = ref('')
const passwordError = ref<Deferred | string>('')

async function changePassword() {
  if (busy.value) return
  passwordError.value = ''
  if (next.value !== again.value) {
    passwordError.value = msg('accountPasswordMismatch')
    return
  }
  busy.value = 'password'
  try {
    const body = await api.changeMyPassword(current.value, next.value)
    current.value = ''
    next.value = ''
    again.value = ''
    report(msg('accountPasswordChanged', { count: body.revoked_sessions }))
  } catch (e) {
    if (e instanceof ApiError && e.status === 403) passwordError.value = msg('accountPasswordWrong')
    else if (e instanceof ApiError && e.status === 429) passwordError.value = msg('loginThrottled')
    else passwordError.value = requestError(e)
  } finally {
    busy.value = ''
  }
}
</script>

<template>
  <PageHeader :title="t('navAccount')" :sub="t('accountIntro')" />

  <Notice :message="notice" :kind="noticeKind" @dismiss="notice = ''" />

  <div v-if="principal" class="sections">
    <section aria-labelledby="h-profile">
      <h2 id="h-profile">{{ t('accountProfile') }}</h2>
      <p class="muted">{{ t('accountProfileIntro') }}</p>
      <dl v-if="api.identityOf(principal) || roles.length" class="facts">
        <div v-if="api.identityOf(principal)">
          <dt>{{ t('accountSignsInAs') }}</dt>
          <dd :title="api.identityTitleOf(principal)">{{ api.identityOf(principal) }}</dd>
        </div>
        <div v-if="roles.length">
          <dt>{{ t('navRoles') }}</dt>
          <dd>{{ roles.join(' · ') }}</dd>
        </div>
      </dl>
      <form class="inline-form" @submit.prevent="saveName">
        <label class="field">
          <span>{{ t('displayName') }}</span>
          <input v-model="name" type="text" maxlength="128" autocomplete="name" required />
        </label>
        <button class="primary" type="submit"
          :disabled="!!busy || !name.trim() || name.trim() === principal.display_name"
          :aria-busy="busy === 'name'">{{ busy === 'name' ? t('saving') : t('save') }}</button>
      </form>
    </section>

    <section aria-labelledby="h-password">
      <h2 id="h-password">{{ t('accountPassword') }}</h2>
      <template v-if="hasPassword">
        <p class="muted">{{ t('accountPasswordIntro') }}</p>
        <form class="password-form" @submit.prevent="changePassword">
          <label class="field">
            <span>{{ t('accountCurrentPassword') }}</span>
            <input v-model="current" type="password" autocomplete="current-password" required />
          </label>
          <label class="field">
            <span id="password-label">{{ t('accountNewPassword') }}</span>
            <input v-model="next" aria-labelledby="password-label" type="password" autocomplete="new-password" required minlength="8" maxlength="256" aria-describedby="password-rule" />
            <small id="password-rule" class="muted">{{ t('passwordRule') }}</small>
          </label>
          <label class="field">
            <span>{{ t('accountConfirmPassword') }}</span>
            <input v-model="again" type="password" autocomplete="new-password" required minlength="8" maxlength="256" />
          </label>
          <Notice :message="passwordError" kind="error" @dismiss="passwordError = ''" />
          <div>
            <button class="primary" type="submit"
              :disabled="!!busy || !current || !next || !again"
              :aria-busy="busy === 'password'">{{ busy === 'password' ? t('saving') : t('accountPasswordChange') }}</button>
          </div>
        </form>
      </template>
      <p v-else class="muted">{{ t('accountNoPassword') }}</p>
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

.facts {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-5);
  margin-bottom: var(--space-4);
}

.facts dt {
  color: var(--c-text-muted);
  font-size: var(--text-sm);
}

.facts dd {
  margin: 0;
  overflow-wrap: anywhere;
}

.inline-form {
  display: flex;
  gap: var(--space-3);
  align-items: end;
  flex-wrap: wrap;
}

.inline-form .field {
  max-width: 22rem;
  flex: 1;
}

.password-form {
  display: grid;
  gap: var(--space-3);
  max-width: 22rem;
}
</style>
