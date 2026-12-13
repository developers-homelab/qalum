<script setup lang="ts">
import { computed, watch } from 'vue'
import { useRoute } from 'vue-router'
import AppIcon from './AppIcon.vue'
import { locale, localeNames, setLocale, t } from '../i18n'
import type { LocaleName } from '../i18n'
import { administrative, principal, roles, serverVersion } from '../session'
import { hasPermission } from '../requestState'
import { pendingCount, refreshPendingCount } from '../views/access/shared'
import { accessTabs } from '../views/access/tabs'

defineProps<{ closable?: boolean }>()
const emit = defineEmits<{ dismiss: []; signOut: [] }>()
const route = useRoute()
const yours = computed(() => [
  ...(!administrative.value ? [{ name: 'overview', label: t('navOverview'), icon: 'overview' }] : []),
  { name: 'mine', label: t('navMine'), icon: 'tunnels' },
  { name: 'credentials', label: t('navCredentials'), icon: 'key' },
  { name: 'devices', label: t('navDevices'), icon: 'device' },
  // RM-003: an account with none of remote:enable, remote:use, or
  // remote:configure has no devices to show.
  ...(hasPermission('remote:enable') || hasPermission('remote:use') || hasPermission('remote:configure') ? [{ name: 'remote', label: t('navRemote'), icon: 'remote' }] : []),
  { name: 'account', label: t('navAccount'), icon: 'account' },
])
// The manage group: every account sees it for settings; each other entry
// appears to whoever holds its permission.
const deployment = computed(() => [
  ...(administrative.value ? [{ name: 'overview', label: t('navOverview'), icon: 'overview', permission: '' }] : []),
  { name: 'connections', label: t('navConnections'), icon: 'tunnels', permission: 'tunnels:read.any' },
  { name: 'sessions', label: t('navSessions'), icon: 'history', permission: 'tunnels:read.any' },
  // 存取管理 holds the accounts, the approvals and the roles: one entry, shown
  // to whoever may open any of its tabs.
  ...(accessTabs().length ? [{ name: 'access', label: t('uiSectionAccess'), icon: 'users', permission: '' }] : []),
  { name: 'remote-admin', label: t('navRemoteAdmin'), icon: 'remote', permission: 'remote:manage' },
  { name: 'audit', label: t('navAudit'), icon: 'audit', permission: 'audit:read' },
  { name: 'settings', label: t('navSettings'), icon: 'gear', permission: '' },
].filter((item) => !item.permission || hasPermission(item.permission)))
function pickLocale(event: Event) { setLocale((event.target as HTMLSelectElement).value as LocaleName) }

/** The entry the current page belongs to: every tab of an area marks its entry. */
function current(name: string): boolean {
  const at = String(route.name ?? '')
  return at === name || (name === 'access' && at.startsWith('access-'))
}
const readsQueue = ['overview', 'access-pending']
watch(() => route.path, () => {
  if (!readsQueue.includes(String(route.name ?? ''))) void refreshPendingCount()
}, { immediate: true })
</script>
<template>
  <nav id="nav" class="nav-content" :aria-label="t('navPrimary')">
    <div class="nav-brand-row">
      <RouterLink class="nav-brand" :to="{ name: 'mine' }" @click="emit('dismiss')">
        <img class="nav-mark" src="/logo/qalum-mark.webp" alt="" width="34" height="34" decoding="async" />
        <span>qalum</span>
      </RouterLink>
      <button v-if="closable" class="nav-close" :aria-label="t('uiCloseNav')" @click="emit('dismiss')"><AppIcon name="close" /></button>
    </div>
    <div class="nav-groups">
      <section>
        <h2>{{ t('navGroupYours') }}</h2>
        <ul>
          <li v-for="item in yours" :key="item.name">
            <RouterLink :to="{ name: item.name }" :aria-label="item.label" :title="item.label" :class="{ 'is-active': route.name === item.name }"
              :aria-current="route.name === item.name ? 'page' : undefined" @click="emit('dismiss')">
              <AppIcon :name="item.icon" /><span>{{ item.label }}</span>
            </RouterLink>
          </li>
        </ul>
      </section>
      <section>
        <h2>{{ t('navGroupManage') }}</h2>
        <ul>
          <li v-for="item in deployment" :key="item.name" :class="{ 'nav-has-count': item.name === 'access' && pendingCount }">
            <RouterLink :to="item.name === 'settings' ? { path: '/settings' } : { name: item.name }"
              :aria-label="item.label" :title="item.label"
              :class="{ 'is-active': current(item.name) }"
              :aria-current="current(item.name) ? 'page' : undefined" @click="emit('dismiss')">
              <AppIcon :name="item.icon" /><span>{{ item.label }}</span>
            </RouterLink>
            <RouterLink v-if="item.name === 'access' && pendingCount" class="nav-pending" :to="{ name: 'access-pending' }" :aria-label="t('accessPendingCount', { count: pendingCount })" @click="emit('dismiss')"><span class="count count--attention">{{ pendingCount }}</span></RouterLink>
          </li>
        </ul>
      </section>
    </div>
    <footer class="nav-foot">
      <div v-if="principal" class="nav-who">
        <span class="nav-avatar" aria-hidden="true">{{ (principal.display_name || principal.subject).slice(0, 1).toUpperCase() }}</span>
        <div><strong>{{ principal.display_name || principal.subject }}</strong><span class="nav-roles">{{ roles.join(' · ') }}</span></div>
      </div>
      <label class="nav-language"><span class="sr-only">{{ t('language') }}</span>
        <select :value="locale" @change="pickLocale"><option v-for="l in localeNames" :key="l.id" :value="l.id">{{ l.label }}</option></select>
      </label>
      <button class="nav-signout" @click="emit('signOut')"><AppIcon name="logout" :size="17" />{{ t('signOut') }}</button>
      <p v-if="serverVersion" class="nav-version">qalum-server {{ serverVersion }}</p>
    </footer>
  </nav>
</template>
<style scoped>
.nav-content { min-height: 100%; display: flex; flex-direction: column; padding: 1.6rem 1rem 1rem; gap: 2.6rem; background: var(--c-nav); }
.nav-brand-row { display: flex; align-items: center; justify-content: space-between; gap: .5rem; }
.nav-brand { display: inline-flex; gap: .6rem; align-items: center; padding: .25rem .5rem; color: var(--c-text-loud); font-size: 1.55rem; font-weight: 700; letter-spacing: -.045em; text-decoration: none; }
.nav-mark { width: 2.1rem; height: 2.1rem; object-fit: contain; flex: none; }
.nav-close { padding: .4rem; min-width: 44px; }
.nav-groups { flex: 1; display: flex; flex-direction: column; gap: 2rem; }
.nav-groups h2 { font-size: .7rem; font-weight: 650; color: var(--c-text-muted); padding: 0 .8rem; margin-bottom: .65rem; letter-spacing: .07em; }
.nav-groups ul { display: grid; gap: .25rem; }
.nav-groups a { display: flex; align-items: center; gap: .85rem; min-height: 44px; padding: .65rem .8rem; color: var(--c-text-muted); text-decoration: none; border-radius: 8px; font-size: .875rem; line-height: 1.4; }
.nav-groups a:hover { color: var(--c-text); background: var(--c-surface-hover); }
.nav-groups a.is-active { color: var(--c-nav-active-text); background: var(--c-nav-active); font-weight: 650; }
.nav-count { margin-left: auto; }
.nav-foot { display: grid; gap: .75rem; padding: 1.2rem .6rem 0; border-top: 1px solid var(--c-line); }
.nav-who { display: flex; align-items: center; gap: .65rem; min-width: 0; margin-bottom: .25rem; }
.nav-who > div { min-width: 0; overflow-wrap: anywhere; }
.nav-who strong { font-weight: 600; font-size: .875rem; }
.nav-avatar { width: 2.35rem; height: 2.35rem; display: grid; place-items: center; flex: none; background: var(--c-selected); color: var(--c-accent); border-radius: 50%; font-size: 1rem; }
.nav-roles { display: block; color: var(--c-text-muted); font-size: .72rem; margin-top: .1rem; }
.nav-language select { width: 100%; border-color: transparent; background: transparent; padding-inline: .3rem; font-size: .82rem; }
.nav-version { padding-inline: .3rem; color: var(--c-text-muted); font-size: .72rem; overflow-wrap: anywhere; }
.nav-signout { justify-content: flex-start; border-color: transparent; background: transparent; color: var(--c-text-muted); font-size: .82rem; padding-inline: .3rem; }
</style>
