import { createRouter, createWebHistory } from 'vue-router'
import { permissions, ready, restore } from './session'
import MyTunnels from './views/MyTunnels.vue'
import MyCredentials from './views/MyCredentials.vue'
import Access from './views/Access.vue'
import { ACCESS_ENTRY, ACCESS_TABS, accessTabs } from './views/access/tabs'
import Connections from './views/Connections.vue'
import Sessions from './views/Sessions.vue'
import DeviceApproval from './views/DeviceApproval.vue'
import LinkAccount from './views/LinkAccount.vue'
import Overview from './views/Overview.vue'
import MyAccount from './views/MyAccount.vue'
import Audit from './views/Audit.vue'
import RemoteDevices from './views/RemoteDevices.vue'
import RemotePair from './views/RemotePair.vue'
import RemoteAccess from './views/RemoteAccess.vue'
import Settings from './views/Settings.vue'

// History mode, matched by the server's fallback (CN-073): a deep link and a
// reload both have to land on the app rather than a 404.
//
// `meta.permission` is what the navigation renders from, and it is a
// permission rather than a role (AUTH-072): a deployment that defines a third
// role gets the right menu without a frontend change.
export const router = createRouter({
  history: createWebHistory('/console/'),
  routes: [
    { path: '/', redirect: (to) => ({ path: '/mine', hash: to.hash }) },
    { path: '/mine', name: 'mine', component: MyTunnels },
    // AUTH-023: where the URL `qalum login` printed lands. Reachable by
    // every account, because approving your own machine is not an
    // administrative act.
    { path: '/devices/approve', name: 'devices', component: DeviceApproval },
    // AUTH-050: the branch a sign-in that resolves to nobody is offered. No
    // session yet, which is why it is outside the permission-gated set.
    { path: '/link', name: 'link', component: LinkAccount, meta: { anonymous: true } },
    // AUTH-031/032/005: what an account manages for itself. There was no
    // route for any of it, so a device key could only be revoked with curl
    // and an API key secret could only be caught by someone already using
    // the API directly.
    { path: '/credentials', name: 'credentials', component: MyCredentials },
    // The account's own display name and password. A session is enough, as
    // it is on the server: an account fixes its own name without a grant.
    { path: '/account', name: 'account', component: MyAccount },
    // The deployment's own landing page. It adds no capability -- every card
    // on it is composed from a call the console already makes (CN-001) -- so
    // it carries no permission of its own and each card asks for what it
    // needs.
    { path: '/overview', name: 'overview', component: Overview },
    // 存取管理: one page, a tab a path. Every tab is the same component, so
    // moving between them keeps what the page has read; each route carries the
    // permission its tab needs, and /access opens the first the caller has.
    {
      path: '/access',
      name: 'access',
      component: Access,
      meta: { permission: ACCESS_ENTRY, section: 'uiSectionAccess' },
      beforeEnter: (to) => {
        const first = accessTabs()[0]
        return first ? { name: first.route, hash: to.hash, replace: true } : { path: '/mine', hash: to.hash, replace: true }
      },
    },
    ...ACCESS_TABS.map((tab) => ({
      path: `/access/${tab.id}`,
      name: tab.route,
      component: Access,
      // `also`: the area's own entry, which a tab readable on another
      // permission (the changes, audit:read) still needs.
      meta: { permission: tab.permission, also: ACCESS_ENTRY, section: 'uiSectionAccess', tab: tab.id },
    })),
    { path: '/access/users/:id', name: 'access-user', component: Access, meta: { permission: 'users:read', section: 'uiSectionAccess', tab: 'users' } },
    { path: '/access/roles/:name', name: 'access-role', component: Access, meta: { permission: 'roles:assign', section: 'uiSectionAccess', tab: 'roles' } },
    // The settings (DESIGN.qalum-settings.md). Every account has its
    // personal settings, so the route carries no permission; each system page
    // appears to whoever holds the permission that manages it, and the server
    // decides.
    { path: '/settings', redirect: (to) => ({ name: 'settings', params: { scope: 'personal', page: 'security' }, hash: to.hash }) },
    { path: '/settings/:scope/:page?', name: 'settings', component: Settings, meta: { section: 'uiSectionSettings' } },
    // The sign-in providers are a page of the system settings now.
    { path: '/oidc', redirect: (to) => ({ name: 'settings', params: { scope: 'system', page: 'oidc' }, hash: to.hash }) },
    { path: '/connections', name: 'connections', component: Connections, meta: { permission: 'tunnels:read.any' } },
    { path: '/sessions', name: 'sessions', component: Sessions, meta: { permission: 'tunnels:read.any' } },
    { path: '/audit', name: 'audit', component: Audit, meta: { permission: 'audit:read' } },
    // RM-060..RM-062: the owner's paired devices and the connections they
    // allow.
    // RM-060: remote:enable pairs and keeps the channel, remote:use operates,
    // remote:configure manages connections; any one lists the account's devices.
    { path: '/remote', name: 'remote', component: RemoteDevices, meta: { permission: ['remote:enable', 'remote:use', 'remote:configure'] } },
    // RM-011: the confirm_url `qalum remote on` prints. Like the device
    // approval it is a deep link that has to survive a sign-in, so it carries
    // no route permission: the guard would bounce a visitor who is not signed
    // in yet to /mine before the login page could bring them back. The page
    // itself says when the account lacks remote:enable, and the server decides.
    { path: '/remote/pair/:id', name: 'remote-pair', component: RemotePair },
    { path: '/admin/remote', name: 'remote-admin', component: RemoteAccess, meta: { permission: 'remote:manage' } },
    // An unknown path inside the app is the app's own not-found, not the
    // server's: the server cannot tell a mistyped route from a deep link.
    { path: '/:pathMatch(.*)*', redirect: (to) => ({ path: '/mine', hash: to.hash }) },
  ],
})

// The permission on a route is enforced, not merely recorded.
//
// It used to be read only by the navigation bar, so a user without it reached
// the page by typing its address: the API refused every call, and the page
// rendered its filters and its "new user" button anyway -- controls the server
// was always going to refuse. App.vue's own comment says a menu must not offer
// those; the router was the other half of that, and it was missing.
router.beforeEach(async (to) => {
  // One permission, or a list of which any one will do; `also` is a second
  // such condition the route needs as well.
  const needs = [to.meta.permission, to.meta.also].filter(Boolean) as Array<string | string[]>
  if (!needs.length) return true
  // Permissions arrive from the server after sign-in. Waiting for that answer
  // rather than guessing keeps a legitimate administrator from being bounced
  // off their own page on a cold load.
  if (!ready.value) {
    await restore()
  }
  const holds = (need: string | string[]) => (Array.isArray(need) ? need : [need]).some((p) => permissions.value.includes(p))
  if (needs.every(holds)) return true
  return { path: '/mine', hash: to.hash }
})

// Focus follows the navigation.
//
// A single-page application changes the whole screen without telling anyone:
// focus stays on the link that was clicked, so a keyboard or screen-reader
// user is still at the top of the menu with no idea the page underneath it
// changed. Moving focus to main is the standard answer, and the skip link in
// the shell is the other half of it.
//
// Guarded on `from.name` so a cold load does not steal focus from whatever the
// browser restored, and preventScroll so moving focus does not fight the
// router's own scroll position. A change of the query alone is not a new page,
// and neither is a tab of the same page (the settings scopes, the access
// management tabs, each its own path): focus stays on the tab the user chose.
router.afterEach((to, from) => {
  if (!from.name || to.path === from.path) return
  requestAnimationFrame(() => {
    if (document.activeElement?.getAttribute('role') === 'tab') return
    const main = document.getElementById('content')
    if (main instanceof HTMLElement) main.focus({ preventScroll: true })
  })
})
