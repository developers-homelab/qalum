<script setup lang="ts">
import { onMounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { ApiError, methods, oidcStartURL } from '../api'
import type { AuthMethods } from '../api'
import { locale, localeNames, msg, render, setLocale, t } from '../i18n'
import type { Deferred, LocaleName } from '../i18n'
import { signIn } from '../session'
import { phase } from '../daylight'
import AppearanceControl from '../components/AppearanceControl.vue'
import BurrowScene from '../components/BurrowScene.vue'
import AppIcon from '../components/AppIcon.vue'

// The sign-in page is drawn in place of the page that asked for it, so the
// current route is where to come back to after an IdP login (AUTH-028). A
// password login never leaves the page and needs nothing.
const route = useRoute()

const username = ref('')
const password = ref('')
const showPassword = ref(false)
const busy = ref(false)
const error = ref<Deferred | string>('')
const discoveryFailed = ref(false)
const offered = ref<AuthMethods>({ local_accounts: true, providers: [] })
async function discover() {
  discoveryFailed.value = false
  try { offered.value = await methods() }
  catch { discoveryFailed.value = true }
}
function readLoginError() {
  const raw = window.location.hash || route.hash
  const hash = new URLSearchParams(raw.replace(/^#/, ''))
  const reason = hash.get('login_error')
  if (reason) {
    error.value = reason
    history.replaceState(null, '', window.location.pathname + window.location.search)
  }
}
onMounted(() => {
  void discover()
  readLoginError()
})
watch(() => route.fullPath, () => {
  if (window.location.hash) readLoginError()
})
async function submit() {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try { await signIn(username.value, password.value); password.value = '' }
  catch (e) {
    if (e instanceof ApiError && e.status === 429) error.value = msg('loginThrottled')
    else if (e instanceof ApiError && e.status === 404) error.value = msg('loginUnavailable')
    // 503: the server could not check the password at all (ID-081).
    else if (e instanceof ApiError && e.status === 503) error.value = msg('loginTryLater')
    else error.value = msg('loginFailed')
  } finally { busy.value = false }
}
function pickLocale(event: Event) { setLocale((event.target as HTMLSelectElement).value as LocaleName) }
</script>
<template>
  <div class="login">
    <header class="login-top">
      <AppearanceControl />
    </header>
    <main class="login-main">
      <BurrowScene variant="login" />
      <section class="login-card" aria-labelledby="login-title">
        <p class="login-brand">
          <img class="login-brand__mark" src="/logo/qalum-mark.webp" alt="" width="40" height="40" decoding="async" />
          <span>qalum</span>
        </p>
        <h1 id="login-title">{{ t('uiWelcome') }}</h1>
        <p class="login-intro">{{ t('uiLoginIntro') }}</p>
        <p v-if="error" class="login-error" role="alert">{{ render(error) }}</p>
        <div v-if="discoveryFailed" class="login-error" role="alert">
          <p>{{ t('errorUnreachable') }}</p><button class="link" @click="discover">{{ t('retry') }}</button>
        </div>
        <form v-if="offered.local_accounts" class="login-form" @submit.prevent="submit">
          <label class="field"><span>{{ t('username') }}</span>
            <input v-model="username" name="username" type="text" autocomplete="username" autocapitalize="none" spellcheck="false" required />
          </label>
          <div class="field">
            <label for="login-password" class="field-label">{{ t('password') }}</label>
            <div class="login-password">
              <input id="login-password" v-model="password" name="password" :type="showPassword ? 'text' : 'password'" autocomplete="current-password" required />
              <button type="button" class="login-reveal" :aria-label="t(showPassword ? 'uiHidePassword' : 'uiShowPassword')" :aria-pressed="showPassword" @click="showPassword = !showPassword">
                <svg viewBox="0 0 24 24" width="19" height="19" fill="none" stroke="currentColor" stroke-width="1.5" aria-hidden="true"><path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12Z"/><circle cx="12" cy="12" r="3"/></svg>
              </button>
            </div>
          </div>
          <button class="primary login-submit" type="submit" :disabled="busy || !username || !password">
            {{ busy ? t('signingIn') : t('signIn') }}<AppIcon v-if="!busy" name="arrow" :size="18" />
          </button>
        </form>
        <div v-if="offered.providers.length" class="login-providers">
          <p v-if="offered.local_accounts" class="login-divider">{{ t('orContinueWith') }}</p>
          <a v-for="provider in offered.providers" :key="provider.id" class="login-provider" :href="oidcStartURL(provider.id, route.fullPath.split('#')[0])">
            {{ t('signInWith', { provider: provider.label }) }}
          </a>
        </div>
        <p v-if="!offered.local_accounts && !offered.providers.length" class="empty">{{ t('noLoginMethod') }}</p>
        <label class="login-language"><span class="sr-only">{{ t('language') }}</span>
          <select :value="locale" @change="pickLocale"><option v-for="l in localeNames" :key="l.id" :value="l.id">{{ l.label }}</option></select>
        </label>
      </section>
    </main>
    <footer class="login-foot"><span>qalum</span><span>{{ t('uiLocalLight') }} <span aria-hidden="true">/</span> {{ t(`uiPhase_${phase}`) }}</span></footer>
  </div>
</template>
<style scoped>
.login { position: relative; min-height: 100dvh; background: var(--c-ground); }
.login-top { position: absolute; top: 1.25rem; right: 2rem; z-index: 5; }
.login-main { position: relative; isolation: isolate; display: grid; grid-template-columns: 54% 38%; justify-content: center; align-items: center; min-height: max(46rem, 100dvh); padding: 4.5rem 0 4.5rem; }
.login-brand { display: inline-flex; align-items: center; gap: .65rem; font-size: 2.1rem; font-weight: 750; letter-spacing: -.045em; color: var(--c-text-loud); margin-bottom: 1.5rem; }
.login-brand__mark { width: 2.5rem; height: 2.5rem; object-fit: contain; flex: none; }
.login-card { position: relative; z-index: 2; grid-column: 2; width: 100%; max-width: 28rem; padding: 2.3rem 2.6rem; border: 1px solid color-mix(in srgb, var(--c-line) 78%, transparent); border-radius: 18px; background: color-mix(in srgb, var(--c-surface) 88%, transparent); backdrop-filter: blur(16px); box-shadow: var(--shadow-2); justify-self: center; }
.login-card h1 { font-size: 1.75rem; font-weight: 700; letter-spacing: -.035em; }
.login-intro { margin-top: .45rem; color: var(--c-text-muted); line-height: 1.6; font-size: .875rem; }
.login-form { display: grid; gap: 1rem; margin-top: 1.6rem; }
.login-form .field > span, .login-form .field-label { font-size: .82rem; font-weight: 600; }
.login-form input { min-height: 46px; }
.login-password { position: relative; }
.login-password input { padding-right: 3rem; }
.login-reveal { position: absolute; right: 1px; top: 1px; width: 44px; height: 44px; border: 0; background: transparent; color: var(--c-text-muted); padding: 0; }
.login-submit { width: 100%; margin-top: .25rem; justify-content: center; min-height: 46px; gap: .8rem; }
.login-providers { display: grid; gap: .7rem; margin-top: 1rem; }
.login-divider { display: flex; align-items: center; gap: .7rem; color: var(--c-text-muted); font-size: .75rem; white-space: nowrap; }
.login-divider::before, .login-divider::after { content: ''; height: 1px; background: var(--c-line); flex: 1; }
.login-provider { display: flex; justify-content: center; align-items: center; min-height: 44px; text-align: center; padding: .65rem; border: 1px solid var(--c-line-strong); border-radius: 6px; text-decoration: none; color: var(--c-text); font-size: .85rem; background: var(--c-surface-raised); overflow-wrap: anywhere; }
.login-provider:hover { background: var(--c-surface-hover); }
.login-language { display: block; margin-top: 1.3rem; padding-top: .65rem; border-top: 1px solid var(--c-line); }
.login-language select { max-width: 100%; font-size: .8rem; border: 0; background: transparent; padding-left: 0; }
.login-error { margin-top: 1rem; padding: .75rem; color: var(--c-danger); border-left: 2px solid var(--c-danger); background: var(--c-surface-raised); font-size: .85rem; overflow-wrap: anywhere; }
.login-foot { position: absolute; bottom: .7rem; left: 3rem; right: 3rem; display: flex; justify-content: space-between; gap: 1rem; color: var(--c-text-muted); font-size: .72rem; }
.login-foot > span:first-child { visibility: hidden; }
.login-foot span span { margin-inline: .5rem; }
@media (max-width: 63.99rem) { .login-main { grid-template-columns: 48% 44%; min-height: max(45rem, 100dvh); } .login-card { padding: 2rem 1.6rem; } }
@media (max-width: 44rem) {
  .login-top { right: 1.25rem; top: 1rem; }
  .login-main { display: block; padding: 5rem 1.25rem 17rem; min-height: 100dvh; }
  .login-card { margin-inline: auto; padding: 1.7rem; max-width: 27rem; }
  .login-brand { margin-bottom: 1.2rem; font-size: 1.85rem; }
  .login-foot { left: 1.25rem; right: 1.25rem; bottom: .4rem; font-size: .65rem; }
}
</style>
