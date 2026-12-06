<script setup lang="ts">
import { onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import AmbientLight from './components/AmbientLight.vue'
import AppNav from './components/AppNav.vue'
import AppIcon from './components/AppIcon.vue'
import AppearanceControl from './components/AppearanceControl.vue'
import ConfirmDialog from './components/ConfirmDialog.vue'
import LoginView from './views/LoginView.vue'
import { phase } from './daylight'
import { t } from './i18n'
import type { Messages } from './i18n'
import { principal, ready, restore, signOut } from './session'
const route = useRoute()
const router = useRouter()
const drawer = ref(false)
onMounted(restore)
watch(() => route.fullPath, () => { drawer.value = false })
async function doSignOut() { drawer.value = false; await signOut(); await router.push('/mine') }
</script>
<template>
  <AmbientLight />
  <ConfirmDialog />
  <div v-if="!ready" class="boot" role="status">{{ t('loading') }}</div>
  <template v-else-if="!principal && route.meta.anonymous">
    <header class="anonymous-bar">
      <span class="wordmark">
        <img class="wordmark__mark" src="/logo/qalum-mark.webp" alt="" width="30" height="30" decoding="async" />
        <span>qalum</span>
      </span>
      <AppearanceControl />
    </header>
    <main><RouterView /></main>
  </template>
  <LoginView v-else-if="!principal" />
  <div v-else class="app-shell">
    <a class="skip-link" href="#content">{{ t('skipToContent') }}</a>
    <AppNav :open="drawer" @dismiss="drawer = false" @sign-out="doSignOut" />
    <div class="app-body">
      <header class="app-bar">
        <div class="app-bar__context">
          <button class="app-bar__menu" :aria-expanded="drawer" aria-controls="nav" :aria-label="t('menu')" @click="drawer = true"><AppIcon name="menu" /></button>
          <span>{{ t('uiConsole') }}</span>
          <template v-if="route.meta.section">
            <span aria-hidden="true">/</span>
            <span>{{ t(route.meta.section as keyof Messages) }}</span>
          </template>
        </div>
        <div class="app-bar__tools">
          <span class="phase-label">{{ t(`uiPhase_${phase}`) }}</span>
          <AppearanceControl />
        </div>
      </header>
      <main id="content" class="app-main" tabindex="-1"><div class="page"><RouterView /></div></main>
    </div>
  </div>
</template>
<style scoped>
.boot { min-height: 100dvh; display: grid; place-content: center; color: var(--c-text-muted); }
.app-bar { min-height: 5rem; padding: .75rem 2.5rem; display: flex; align-items: center; justify-content: space-between; gap: 1rem; border-bottom: 1px solid var(--c-line); background: var(--c-ground); }
.app-bar__context, .app-bar__tools { display: flex; align-items: center; gap: 1rem; }
.app-bar__context { font-size: .8rem; color: var(--c-text-muted); }
.app-bar__menu { padding: .5rem; min-width: 44px; }
.phase-label { color: var(--c-text-muted); font-size: .78rem; }
.anonymous-bar { display: flex; align-items: center; justify-content: space-between; gap: 1rem; padding: 1.5rem 2rem; }
.wordmark { display: inline-flex; align-items: center; gap: .55rem; font-size: 1.5rem; font-weight: 700; letter-spacing: -.045em; color: var(--c-text-loud); }
.wordmark__mark { width: 1.9rem; height: 1.9rem; object-fit: contain; flex: none; }
@media (min-width: 64rem) { .app-bar__menu { display: none; } }
@media (max-width: 63.99rem) { .app-bar { padding: .75rem 1.25rem; min-height: 4.5rem; } }
@media (max-width: 30rem) { .app-bar { padding-inline: 1rem; } .phase-label { display: none; } .app-bar__context { gap: .5rem; } }
</style>
