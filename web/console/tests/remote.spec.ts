import { redesignEn, redesignZhTW, redesignJa } from '../src/locales/redesign'
import { test, expect, type Locator, type Page } from '@playwright/test'
import AxeBuilder from '@axe-core/playwright'
import { currentPassword, mockConsole, noPageOverflow, remoteAdminPermissions, remoteConfigurePermissions, remotePairing, remoteUserPermissions, seedAppearance, userPermissions } from './fixtures'
import { remoteEn, remoteJa, remoteZhTW } from '../src/locales/remote'

// remote.spec.ts covers the Remote pages of the console (RM-060..RM-063): the
// owner's devices and the connections they allow, the pairing confirmation
// (RM-011) and the administrator's Remote access page.

const uuid = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/
const openPath = (device: string, conn: string) => `POST /me/remote/devices/${device}/connections/${conn}/open`
const closePath = (device: string, conn: string) => `POST /me/remote/devices/${device}/connections/${conn}/close`

test.beforeEach(async ({ page }) => {
  await seedAppearance(page)
})

const device = (page: Page, id: string) => page.getByTestId(`remote-device-${id}`)
// A connection's row, not the result row under it, whose sentence names the
// connection too.
const row = (page: Page, name: RegExp) =>
  device(page, 'rd_devbox').getByRole('row', { name }).filter({ hasNot: page.locator('.notice') })
// The row right under a connection's row, where the answer to its button is said.
const resultOf = (r: Locator) => r.locator('xpath=following-sibling::tr[1][contains(@class, "result-row")]')
const dialog = (page: Page) => page.getByRole('dialog')
const said = (page: Page, text: string) => page.locator('.notice').filter({ hasText: text })
// The owners appear in both admin tables, so rows are found within their section.
const accounts = (page: Page) => page.locator('section[aria-labelledby="h-remote-users"]')
const adminDevices = (page: Page) => page.locator('section[aria-labelledby="h-remote-devices"]')

async function openRemote(page: Page) {
  await page.goto('/console/remote')
  await expect(page.getByRole('heading', { name: 'Remote tunnel control', level: 1 })).toBeVisible()
  await expect(device(page, 'rd_devbox')).toBeVisible()
}

async function confirmIn(page: Page, label: string) {
  await dialog(page).getByRole('button', { name: label, exact: true }).click()
  await expect(dialog(page)).toHaveCount(0)
}

async function axe(page: Page, scope = 'main') {
  const result = await new AxeBuilder({ page }).include(scope).withTags(['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa']).analyze()
  expect(result.violations, JSON.stringify(result.violations, null, 2)).toEqual([])
}

for (const [who, permissions, mine, admin] of [
  ['an account without remote:enable or remote:use', userPermissions, false, false],
  ['an account with remote:enable only', [...userPermissions, 'remote:enable'], true, false],
  ['an account with remote:use only', [...userPermissions, 'remote:use'], true, false],
  ['an account with remote:enable and remote:use', remoteUserPermissions, true, false],
  ['an administrator with remote:manage', remoteAdminPermissions, true, true],
] as const) {
  test(`the Remote pages are offered to ${who} only as far as it holds them`, async ({ page }) => {
    await mockConsole(page, { permissions: [...permissions] })
    await page.goto('/console/mine')
    const nav = page.locator('nav')
    await expect(nav.getByRole('link', { name: 'My tunnels', exact: true })).toBeVisible()
    await expect(nav.getByRole('link', { name: 'Remote tunnel control', exact: true })).toHaveCount(mine ? 1 : 0)
    await expect(nav.getByRole('link', { name: 'Remote pairings', exact: true })).toHaveCount(admin ? 1 : 0)
    // The route permission is enforced, not only the menu.
    await page.goto('/console/remote')
    await expect(page).toHaveURL(mine ? /\/console\/remote$/ : /\/console\/mine$/)
    await page.goto('/console/admin/remote')
    await expect(page).toHaveURL(admin ? /\/console\/admin\/remote$/ : /\/console\/mine$/)
  })
}

test('each device says whether it is there; only an online, synced device offers its connections', async ({ page }) => {
  await mockConsole(page, { permissions: remoteUserPermissions })
  await openRemote(page)

  const devbox = device(page, 'rd_devbox')
  await expect(devbox.getByRole('heading', { name: 'devbox', level: 2 })).toBeVisible()
  for (const tag of ['online', 'Remote on', 'synced']) await expect(devbox.locator('.tag', { hasText: new RegExp(`^${tag}$`) })).toBeVisible()
  await expect(devbox).toContainText('Studio Mac · devbox')
  await expect(devbox).toContainText('via node harbor-tpe-01')
  await expect(devbox.getByRole('region', { name: 'Connections on devbox' })).toBeVisible()

  // A local config's connections carry its directory name, the user config's read as such.
  const web = row(page, /shop \/ web/)
  await expect(web).toContainText('localhost:3000')
  await expect(web).toContainText('closed')
  await expect(web).toContainText('expected https://shop-web.qalum.example.test')
  await expect(web.getByRole('button', { name: 'Open…' })).toBeEnabled()
  const nas = row(page, /User config \/ nas/)
  await expect(nas).toContainText('running')
  await expect(nas).toContainText('local')
  await expect(nas.getByRole('link', { name: /https:\/\/nas\.qalum\.example\.test/ })).toHaveAttribute('href', 'https://nas.qalum.example.test/')
  await expect(nas.getByRole('button', { name: 'Close…' })).toBeEnabled()
  await expect(row(page, /shop \/ api/)).toContainText('assigned when it opens')

  // Offline: when it was last seen, and nothing to act on but the pairing.
  await page.getByRole('tab', { name: 'travel-laptop', exact: true }).click()
  const laptop = device(page, 'rd_laptop')
  const lastSeen = await page.evaluate((at) => new Date(at).toLocaleString(), '2026-11-20T08:00:00Z')
  await expect(laptop.locator('.tag', { hasText: /^offline$/ })).toBeVisible()
  await expect(laptop).toContainText(`Last seen ${lastSeen}`)
  await expect(laptop).toContainText('Offline. Its connections can be opened and closed again once it is back online')
  await expect(laptop.getByRole('button', { name: /Open|Close/ })).toHaveCount(0)
  await expect(laptop.getByRole('table')).toHaveCount(0)
  await expect(laptop.getByRole('button', { name: 'Revoke pairing' })).toBeEnabled()

  // Online but not synced: the same, said differently.
  await page.getByRole('tab', { name: 'build-box', exact: true }).click()
  const build = device(page, 'rd_build')
  await expect(build.locator('.tag', { hasText: /^not synced$/ })).toBeVisible()
  await expect(build).toContainText('it has not reported its connections yet')
  await expect(build.getByRole('button', { name: /Open|Close/ })).toHaveCount(0)
  await axe(page)
})

test('an account with remote:enable alone sees its devices but is not offered to open or close', async ({ page }) => {
  // RM-003: operating is remote:use's. The server refuses it too; the page
  // does not offer what would be refused, and says why.
  const state = await mockConsole(page, { permissions: [...userPermissions, 'remote:enable'] })
  await openRemote(page)
  await expect(page.getByText('does not hold the remote:use permission', { exact: false })).toBeVisible()
  const web = row(page, /shop \/ web/)
  await expect(web.getByRole('button', { name: 'Open…' })).toBeDisabled()
  expect(state.calls.filter((c) => c.includes('/open') || c.includes('/close'))).toEqual([])
})

test('opening asks first, naming the device, the target and the expected address', async ({ page }) => {
  const state = await mockConsole(page, { permissions: remoteUserPermissions })
  await openRemote(page)
  const web = row(page, /shop \/ web/)

  await web.getByRole('button', { name: 'Open…' }).click()
  await expect(dialog(page)).toContainText('Open shop / web on devbox?')
  await expect(dialog(page)).toContainText('devbox will publish localhost:3000 at https://shop-web.qalum.example.test.')
  await axe(page, 'dialog[open]')
  // Cancelling sends nothing.
  await confirmIn(page, 'Cancel')
  expect(state.calls.filter((c) => c.includes('/connections/'))).toEqual([])

  await web.getByRole('button', { name: 'Open…' }).click()
  await confirmIn(page, 'Open')
  await expect(said(page, 'Opened shop / web on devbox: https://shop-web.qalum.example.test')).toHaveAttribute('role', 'status')
  const body = state.bodies.get(openPath('rd_devbox', 'c_web')) as { op_id: string; config_version: string }
  expect(body.config_version).toBe('v1')
  expect(body.op_id).toMatch(uuid)
  // The list is the device's report again: running, started remotely.
  await expect(web).toContainText('running')
  await expect(web).toContainText('remote')
  await expect(web.getByRole('button', { name: 'Close…' })).toBeVisible()

  // A connection whose name is assigned at open time says so before opening.
  await row(page, /shop \/ api/).getByRole('button', { name: 'Open…' }).click()
  await expect(dialog(page)).toContainText('devbox will publish localhost:8080. Its public address is assigned when it opens.')
  await confirmIn(page, 'Cancel')
})

test('a double click opens one question and sends one operation; each action has its own op_id', async ({ page }) => {
  const state = await mockConsole(page, { permissions: remoteUserPermissions })
  state.remote.opDelayMs = 500
  await openRemote(page)
  const web = row(page, /shop \/ web/)

  // Two clicks before anything has rendered: the second finds the action
  // taken, so the one question that opens stays tied to a guarded action.
  await web.getByRole('button', { name: 'Open…' }).evaluate((button: HTMLButtonElement) => { button.click(); button.click() })
  await expect(dialog(page)).toHaveCount(1)
  // Asking is not sending: the row does not claim to be opening yet.
  await expect(web.locator('button', { hasText: 'Opening…' })).toHaveCount(0)
  await confirmIn(page, 'Open')
  // In flight: disabled, and saying so.
  await expect(web.getByRole('button', { name: 'Opening…' })).toBeDisabled()
  await expect(web.getByRole('button', { name: 'Opening…' })).toHaveAttribute('aria-busy', 'true')
  await expect(said(page, 'Opened shop / web on devbox')).toBeVisible()
  expect(state.calls.filter((c) => c === openPath('rd_devbox', 'c_web'))).toHaveLength(1)
  const opened = state.bodies.get(openPath('rd_devbox', 'c_web')) as { op_id: string }

  // A real double click: one question, one operation.
  const api = row(page, /shop \/ api/)
  await api.getByRole('button', { name: 'Open…' }).dblclick()
  await expect(dialog(page)).toContainText('Open shop / api on devbox?')
  await confirmIn(page, 'Open')
  await expect(api.getByRole('button', { name: 'Opening…' })).toBeDisabled()
  await expect(said(page, 'Opened shop / api on devbox')).toBeVisible()
  expect(state.calls.filter((c) => c === openPath('rd_devbox', 'c_api'))).toHaveLength(1)

  state.remote.opDelayMs = 0
  await row(page, /User config \/ nas/).getByRole('button', { name: 'Close…' }).click()
  await confirmIn(page, 'Close')
  await expect(said(page, 'Closed User config / nas on devbox.')).toBeVisible()
  const closed = state.bodies.get(closePath('rd_devbox', 'c_nas')) as { op_id: string; instance_id: string }
  expect(closed.op_id).toMatch(uuid)
  expect(closed.op_id).not.toBe(opened.op_id)
})

test('an answer that is not in yet is asked after until it is', async ({ page }) => {
  const state = await mockConsole(page, { permissions: remoteUserPermissions })
  state.remote.opAnswer = 'pending'
  state.remote.pendingPolls = 1
  await openRemote(page)
  const web = row(page, /shop \/ web/)
  await web.getByRole('button', { name: 'Open…' }).click()
  await confirmIn(page, 'Open')
  await expect(web.getByRole('button', { name: 'Opening…' })).toBeDisabled()
  await expect(said(page, 'Opened shop / web on devbox: https://shop-web.qalum.example.test')).toBeVisible({ timeout: 10_000 })
  const { op_id } = state.bodies.get(openPath('rd_devbox', 'c_web')) as { op_id: string }
  // 202 from the open, 202 from the first look, done at the second.
  expect(state.calls.filter((c) => c.startsWith('GET /me/remote/devices/rd_devbox/ops/'))).toEqual([
    `GET /me/remote/devices/rd_devbox/ops/${op_id}`,
    `GET /me/remote/devices/rd_devbox/ops/${op_id}`,
  ])
})

test('a device that never answers is reported as still pending, not as done', async ({ page }) => {
  test.setTimeout(45_000)
  const state = await mockConsole(page, { permissions: remoteUserPermissions })
  state.remote.opAnswer = 'pending'
  state.remote.pendingPolls = 100
  await openRemote(page)
  await row(page, /shop \/ web/).getByRole('button', { name: 'Open…' }).click()
  await confirmIn(page, 'Open')
  await expect(said(page, 'devbox has not answered yet. The list shows the result when it does.')).toHaveAttribute('role', 'alert', { timeout: 15_000 })
  await expect(said(page, 'Opened')).toHaveCount(0)
})

test('a device that went away before answering leaves the result pending confirmation', async ({ page }) => {
  const state = await mockConsole(page, { permissions: remoteUserPermissions })
  state.remote.opAnswer = 'unknown'
  await openRemote(page)
  await row(page, /shop \/ web/).getByRole('button', { name: 'Open…' }).click()
  await confirmIn(page, 'Open')
  await expect(said(page, 'Result pending confirmation: devbox went offline before it answered.')).toHaveAttribute('role', 'alert')
  // Nothing claims it opened, and the row still shows the device's last report.
  await expect(said(page, 'Opened')).toHaveCount(0)
  await expect(row(page, /shop \/ web/)).toContainText('closed')
})

test('a failure the page has no words for shows the device\'s own', async ({ page }) => {
  const state = await mockConsole(page, { permissions: remoteUserPermissions })
  state.remote.opAnswer = 'failed'
  await openRemote(page)
  await row(page, /shop \/ web/).getByRole('button', { name: 'Open…' }).click()
  await confirmIn(page, 'Open')
  await expect(said(page, 'devbox could not open shop / web: the tunnel did not come up (failed)')).toHaveAttribute('role', 'alert')
})

// Every code a device refuses with (RM-041, RM-042), and what the page says
// for it. The device's message is English whatever the reader's language.
const refusalsByCode: Array<[string, keyof typeof remoteEn]> = [
  ['local_port_not_listening', 'remoteNotListening'],
  ['target_changed', 'remoteTargetChanged'],
  ['forbidden_target', 'remoteForbiddenTarget'],
  ['not_allowed', 'remoteNotApproved'],
  ['remote_off', 'remoteTurnedOff'],
  ['already_running', 'remoteAlreadyOpen'],
  ['instance_mismatch', 'remoteRunChanged'],
  ['expired', 'remoteCommandExpired'],
  ['duplicate', 'remoteDuplicate'],
  ['bad_signature', 'remotePairingMismatch'],
  ['wrong_device', 'remotePairingMismatch'],
  ['connection_changed', 'remoteChanged'],
]
const fill = (template: string, vars: Record<string, string>) =>
  Object.entries(vars).reduce((text, [name, value]) => text.replaceAll(`{${name}}`, value), template)

test('each refusal a device names is said in the page\'s words, not the device\'s', async ({ page }) => {
  const state = await mockConsole(page, { permissions: remoteUserPermissions })
  state.remote.opAnswer = 'failed'
  await openRemote(page)
  const web = row(page, /shop \/ web/)
  for (const [code, key] of refusalsByCode) {
    const english = `the device's own sentence for ${code}`
    state.remote.opFailure = { code, message: english }
    await web.getByRole('button', { name: 'Open…' }).click()
    await confirmIn(page, 'Open')
    // Offered again only once the answer is in: two codes share a sentence,
    // and the last one's must not pass for this one's.
    await expect(web.getByRole('button', { name: 'Open…' })).toBeEnabled()
    const text = fill(remoteEn[key], { device: 'devbox', name: 'shop / web', target: 'localhost:3000' })
    // Already open is what was asked for: said, not raised as an error.
    await expect(said(page, text), code).toHaveAttribute('role', code === 'already_running' ? 'status' : 'alert')
    await expect(page.locator('.notice').filter({ hasText: english }), code).toHaveCount(0)
  }
})

test('a port with nothing listening is said in the reader\'s language, naming the target', async ({ page }) => {
  await seedAppearance(page, 'day', false, 'zh-TW')
  const state = await mockConsole(page, { permissions: remoteUserPermissions })
  state.remote.opAnswer = 'failed'
  state.remote.opFailure = { code: 'local_port_not_listening', message: 'nothing is listening on localhost:3000; start the local service first' }
  await page.goto('/console/remote')
  const web = row(page, /shop \/ web/)
  await web.getByRole('button', { name: remoteZhTW.remoteOpen }).click()
  await confirmIn(page, remoteZhTW.remoteOpenGo)
  await expect(said(page, 'devbox 無法開啟 shop / web：localhost:3000 上沒有任何服務在監聽。請先在 devbox 上啟動本機服務，再開啟一次。'))
    .toHaveAttribute('role', 'alert')
  await expect(page.getByText('nothing is listening', { exact: false })).toHaveCount(0)
})

test('the answer to Open is said under the row whose button was pressed, and stays through the list\'s reloads', async ({ page }) => {
  // A banner at the top of the page sat out of sight above the device: the
  // owner pressed Open, the row still said Closed, and nothing else seemed to
  // have happened.
  const state = await mockConsole(page, { permissions: remoteUserPermissions })
  state.remote.opAnswer = 'failed'
  state.remote.opFailure = { code: 'local_port_not_listening', message: 'nothing is listening on localhost:3000' }
  await openRemote(page)
  const web = row(page, /shop \/ web/)
  const api = row(page, /shop \/ api/)
  const text = 'devbox could not open shop / web: nothing is listening on localhost:3000.'
  await web.getByRole('button', { name: 'Open…' }).click()
  await confirmIn(page, 'Open')
  await expect(resultOf(web).locator('.notice').filter({ hasText: text })).toHaveAttribute('role', 'alert')
  await expect(resultOf(web)).toBeInViewport()
  // Only that row: the next connection says nothing, and neither does the top of the page.
  await expect(resultOf(api)).toHaveCount(0)
  await expect(page.locator('.notice')).toHaveCount(1)

  // The list is read again after the action and on its timer; the answer stays.
  const reads = () => state.calls.filter((c) => c === 'GET /me/remote/devices').length
  const before = reads()
  await page.getByRole('button', { name: 'Refresh' }).click()
  await expect.poll(reads).toBeGreaterThan(before)
  await expect(resultOf(web).locator('.notice').filter({ hasText: text })).toBeVisible()

  // Dismissed, it is gone; pressing Open again replaces it with the new answer.
  await resultOf(web).getByRole('button', { name: 'Dismiss' }).click()
  await expect(resultOf(web)).toHaveCount(0)
  state.remote.opAnswer = 'done'
  await web.getByRole('button', { name: 'Open…' }).click()
  await confirmIn(page, 'Open')
  await expect(resultOf(web).locator('.notice').filter({ hasText: 'Opened shop / web on devbox' })).toHaveAttribute('role', 'status')
  await expect(page.locator('.notice').filter({ hasText: text })).toHaveCount(0)
})

test('a connection that changed since the page read it is refused, and the list is read again', async ({ page }) => {
  const state = await mockConsole(page, { permissions: remoteUserPermissions })
  state.remote.opAnswer = 'changed'
  await openRemote(page)
  const reads = () => state.calls.filter((c) => c === 'GET /me/remote/devices').length
  const before = reads()
  await row(page, /shop \/ web/).getByRole('button', { name: 'Open…' }).click()
  await confirmIn(page, 'Open')
  await expect(said(page, 'shop / web changed on devbox since this page read it. The list has been refreshed: check it and try again.')).toHaveAttribute('role', 'alert')
  await expect.poll(reads).toBeGreaterThan(before)

  // The next try carries the version the refreshed list holds.
  state.remote.opAnswer = 'done'
  await row(page, /shop \/ web/).getByRole('button', { name: 'Open…' }).click()
  await confirmIn(page, 'Open')
  await expect(said(page, 'Opened shop / web on devbox')).toBeVisible()
  expect((state.bodies.get(openPath('rd_devbox', 'c_web')) as { config_version: string }).config_version).toBe('v1-changed')
})

test('closing a connection started on the device itself asks first, and is bound to its instance', async ({ page }) => {
  const state = await mockConsole(page, { permissions: remoteUserPermissions })
  await openRemote(page)
  const nas = row(page, /User config \/ nas/)
  await nas.getByRole('button', { name: 'Close…' }).click()
  await expect(dialog(page)).toContainText('Close User config / nas on devbox?')
  await expect(dialog(page)).toContainText('It was started on devbox itself. https://nas.qalum.example.test stops answering')
  await confirmIn(page, 'Cancel')
  expect(state.calls.filter((c) => c === closePath('rd_devbox', 'c_nas'))).toEqual([])

  await nas.getByRole('button', { name: 'Close…' }).click()
  await confirmIn(page, 'Close')
  await expect(said(page, 'Closed User config / nas on devbox.')).toHaveAttribute('role', 'status')
  const body = state.bodies.get(closePath('rd_devbox', 'c_nas')) as { op_id: string; instance_id: string }
  expect(body.instance_id).toBe('inst-nas-1')
  expect(body.op_id).toMatch(uuid)
  await expect(nas).toContainText('closed')
  await expect(nas.getByRole('button', { name: 'Open…' })).toBeVisible()
})

test('a pairing can be revoked, offline device included, after a confirmation', async ({ page }) => {
  const state = await mockConsole(page, { permissions: remoteUserPermissions })
  await openRemote(page)
  await page.getByRole('tab', { name: 'travel-laptop', exact: true }).click()
  const laptop = device(page, 'rd_laptop')
  await laptop.getByRole('button', { name: 'Revoke pairing' }).click()
  await expect(dialog(page)).toContainText('Revoke the pairing with travel-laptop?')
  await confirmIn(page, 'Revoke pairing')
  await expect(said(page, 'Revoked the pairing with travel-laptop.')).toBeVisible()
  expect(state.calls).toContain('DELETE /me/remote/devices/rd_laptop')
  await expect(laptop.locator('.tag', { hasText: /^pairing revoked$/ })).toBeVisible()
  await expect(laptop.getByRole('button', { name: 'Revoke pairing' })).toHaveCount(0)
})

test('pairing: the device, its key and the code, confirmed with the account password', async ({ page }) => {
  const state = await mockConsole(page, { permissions: remoteUserPermissions })
  await page.goto('/console/remote/pair/rd_new')
  await expect(page.getByRole('heading', { name: 'Pair a device', level: 1 })).toBeVisible()
  const card = page.locator('section[aria-labelledby="h-pair-device"]')
  await expect(card.getByRole('heading', { name: 'devbox', level: 2 })).toBeVisible()
  await expect(card).toContainText('Studio Mac')
  await expect(card).toContainText('192.0.2.12')
  await expect(page.getByTestId('pair-fingerprint')).toHaveText(remotePairing().device_key.fingerprint)
  const started = await page.evaluate((at) => new Date(at).toLocaleString(), remotePairing().created_at)
  await expect(card).toContainText(started)
  await expect(card).toContainText("Confirming lets Morgan Chen open and close this machine's connections from this console")
  await axe(page)

  // Typed in lower case without the dash, it is still the code.
  await page.getByLabel('Code', { exact: true }).fill('abcd efgh')
  await page.getByLabel('Your account password', { exact: true }).fill(currentPassword)
  await page.getByRole('button', { name: 'Confirm pairing' }).click()
  await expect(page.getByRole('heading', { name: 'Paired devbox. qalum remote on finishes on that machine by itself.' })).toBeFocused()
  expect(state.bodies.get('POST /me/remote/pairings/rd_new/confirm')).toEqual({ code: 'ABCD-EFGH', password: currentPassword })
  await page.getByRole('link', { name: 'Go to My devices' }).click()
  await expect(page).toHaveURL(/\/console\/remote$/)
  await expect(page.getByRole('heading', { name: 'Remote tunnel control', level: 1 })).toBeVisible()
  // Leaving does not make the pairing page read a pairing with no id.
  expect(state.calls.filter((c) => c.startsWith('GET /me/remote/pairings/'))).toEqual(['GET /me/remote/pairings/rd_new'])
})

test('pairing: a wrong code says how many tries are left, a wrong password says so', async ({ page }) => {
  await mockConsole(page, { permissions: remoteUserPermissions })
  await page.goto('/console/remote/pair/rd_new')
  const code = page.getByLabel('Code', { exact: true })
  const password = page.getByLabel('Your account password', { exact: true })
  await code.fill('WXYZ-2345')
  await password.fill(currentPassword)
  await page.getByRole('button', { name: 'Confirm pairing' }).click()
  await expect(page.getByRole('alert')).toHaveText('That code does not match. 4 attempt(s) left.')
  await expect(code).toBeFocused()
  await expect(code).toHaveValue('')

  await code.fill('ABCD-EFGH')
  await password.fill('not-the-password')
  await page.getByRole('button', { name: 'Confirm pairing' }).click()
  await expect(page.getByRole('alert')).toHaveText('That password is not correct.')
  await expect(password).toBeFocused()
  await expect(password).toHaveValue('')
})

test('pairing: without a password, a session that is not recent is sent to sign in again and comes back', async ({ page }) => {
  const state = await mockConsole(page, { permissions: remoteUserPermissions, noPassword: true })
  state.remote.pairing = { ...remotePairing(), needs_password: false, reauth_ok: false }
  await page.goto('/console/remote/pair/rd_new')
  await expect(page.getByText('Pairing needs a recent sign-in.', { exact: false })).toBeVisible()
  await expect(page.getByLabel('Code', { exact: true })).toHaveCount(0)
  await page.getByRole('button', { name: 'Sign out and sign in again' }).click()
  await expect(page.getByLabel('Username')).toBeVisible()
  expect(state.calls).toContain('POST /auth/logout')
  await expect(page).toHaveURL(/\/console\/remote\/pair\/rd_new$/)

  // The fresh session may confirm, with the code alone.
  state.remote.pairing!.reauth_ok = true
  await page.getByLabel('Username').fill('morgan')
  await page.locator('input[autocomplete="current-password"]').fill('test-password')
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  await expect(page.getByRole('heading', { name: 'Pair a device', level: 1 })).toBeVisible()
  await expect(page.getByLabel('Your account password', { exact: true })).toHaveCount(0)
  await page.getByLabel('Code', { exact: true }).fill('ABCD-EFGH')
  await page.getByRole('button', { name: 'Confirm pairing' }).click()
  await expect(page.getByRole('heading', { name: /^Paired devbox\./ })).toBeFocused()
  expect(state.bodies.get('POST /me/remote/pairings/rd_new/confirm')).toEqual({ code: 'ABCD-EFGH' })
})

test('pairing: the server can still ask for a fresh sign-in', async ({ page }) => {
  const state = await mockConsole(page, { permissions: remoteUserPermissions })
  state.remote.confirmAnswer = 'reauth_required'
  await page.goto('/console/remote/pair/rd_new')
  await page.getByLabel('Code', { exact: true }).fill('ABCD-EFGH')
  await page.getByLabel('Your account password', { exact: true }).fill(currentPassword)
  await page.getByRole('button', { name: 'Confirm pairing' }).click()
  await expect(page.getByText('Pairing needs a recent sign-in.', { exact: false })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Sign out and sign in again' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Confirm pairing' })).toHaveCount(0)
})

test('pairing: an expired pairing says to start over, on submit and on arrival', async ({ page }) => {
  const state = await mockConsole(page, { permissions: remoteUserPermissions })
  state.remote.confirmAnswer = 'expired'
  await page.goto('/console/remote/pair/rd_new')
  await page.getByLabel('Code', { exact: true }).fill('ABCD-EFGH')
  await page.getByLabel('Your account password', { exact: true }).fill(currentPassword)
  await page.getByRole('button', { name: 'Confirm pairing' }).click()
  const expired = page.getByText('This pairing has expired, or was cancelled after too many wrong codes.', { exact: false })
  await expect(expired).toBeVisible()
  await expect(page.getByRole('button', { name: 'Confirm pairing' })).toHaveCount(0)
  await page.reload()
  await expect(expired).toBeVisible()
  await expect(page.getByLabel('Code', { exact: true })).toHaveCount(0)
})

test('pairing: a link to nothing, or to somebody else\'s pairing, says so', async ({ page }) => {
  await mockConsole(page, { permissions: remoteUserPermissions })
  await page.goto('/console/remote/pair/rd_someone_else')
  await expect(page.getByText('No pairing is waiting under this link for this account.', { exact: false })).toBeVisible()
  await expect(page.getByLabel('Code', { exact: true })).toHaveCount(0)
})

test('pairing: the confirm link survives signing in, by password or through a provider', async ({ page }) => {
  await mockConsole(page, { signedIn: false, permissions: remoteUserPermissions })
  await page.goto('/console/remote/pair/rd_new')
  await expect(page.getByLabel('Username')).toBeVisible()
  // An IdP sign-in comes back to the same route (AUTH-028).
  await expect(page.getByRole('link', { name: 'Sign in with Work SSO' })).toHaveAttribute('href', /return=%2Fremote%2Fpair%2Frd_new$/)
  await page.getByLabel('Username').fill('morgan')
  await page.locator('input[autocomplete="current-password"]').fill('test-password')
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  await expect(page.getByRole('heading', { name: 'Pair a device', level: 1 })).toBeVisible()
  await expect(page).toHaveURL(/\/console\/remote\/pair\/rd_new$/)
  await expect(page.getByLabel('Code', { exact: true })).toBeVisible()
})

test('pairing: an account without remote:enable is told so instead of being offered the form', async ({ page }) => {
  // remote:use alone operates devices; pairing one is remote:enable's (RM-003).
  const state = await mockConsole(page, { permissions: [...userPermissions, 'remote:use'] })
  await page.goto('/console/remote/pair/rd_new')
  await expect(page.getByText('does not hold the remote:enable permission', { exact: false })).toBeVisible()
  await expect(page.getByLabel('Code', { exact: true })).toHaveCount(0)
  expect(state.calls.filter((c) => c.includes('/remote/'))).toEqual([])
})

test('admin: the system default changes only after confirmation and says what it revoked', async ({ page }) => {
  const state = await mockConsole(page, { permissions: remoteAdminPermissions })
  // The Remote setting is a page of the system settings
  // (DESIGN.qalum-settings.md); the devices stay on the Remote page.
  await page.goto('/console/admin/remote')
  await page.getByRole('link', { name: 'Remote policy', exact: true }).first().click()
  await expect(page).toHaveURL(/\/console\/settings\/system\/remote$/)
  await expect(page.getByRole('heading', { name: 'Remote policy', level: 2 })).toBeVisible()
  const select = page.getByRole('combobox', { name: 'System default', exact: true })
  await expect(select).toHaveValue('deny')

  await select.selectOption('allow')
  await expect(dialog(page)).toContainText('Allow Remote for every account that follows the system default?')
  await confirmIn(page, 'Cancel')
  await expect(select).toHaveValue('deny')
  expect(state.calls.filter((c) => c.startsWith('PUT '))).toEqual([])

  await select.selectOption('allow')
  await confirmIn(page, 'Allow')
  await expect(said(page, 'The system default is now allow.')).toBeVisible()
  expect(state.bodies.get('PUT /admin/remote/policy')).toEqual({ default: 'allow' })
  await expect(select).toHaveValue('allow')
  // Alex follows the default, so Alex is now allowed by it.
  const alex = accounts(page).getByRole('row', { name: /Alex Rivera/ })
  await expect(alex).toContainText('allowed')
  await expect(alex).toContainText('system default')

  await select.selectOption('deny')
  await expect(dialog(page)).toContainText('Their pairings are revoked now')
  await confirmIn(page, 'Deny')
  await expect(said(page, 'The system default is now deny. 2 pairing(s) revoked.')).toBeVisible()
  await expect(alex).toContainText('denied')
  await axe(page)
})

test('admin: an account\'s own setting overrides the default; taking Remote away asks first', async ({ page }) => {
  const state = await mockConsole(page, { permissions: remoteAdminPermissions })
  await page.goto('/console/settings/system/remote')
  const alex = accounts(page).getByRole('row', { name: /Alex Rivera/ })
  const alexSetting = page.getByLabel('Remote setting for Alex Rivera')
  await expect(alexSetting).toHaveValue('follow')
  await expect(alex).toContainText('denied')
  await expect(alex).toContainText('system default')

  // Granting revokes nothing, so it does not ask.
  await alexSetting.selectOption('allow')
  await expect(said(page, 'Saved the Remote setting for Alex Rivera. 0 pairing(s) revoked.')).toBeVisible()
  expect(state.bodies.get('PUT /admin/users/person-2/remote')).toEqual({ access: 'allow' })
  await expect(alex).toContainText('allowed')
  await expect(alex).toContainText('set for this account')

  const morgan = page.getByLabel('Remote setting for Morgan Chen')
  await morgan.selectOption('deny')
  await expect(dialog(page)).toContainText('Deny Remote for Morgan Chen? Their pairings are revoked now.')
  await confirmIn(page, 'Cancel')
  await expect(morgan).toHaveValue('allow')
  await morgan.selectOption('deny')
  await confirmIn(page, 'Deny')
  await expect(said(page, 'Saved the Remote setting for Morgan Chen. 1 pairing(s) revoked.')).toBeVisible()
  await expect(accounts(page).getByRole('row', { name: /Morgan Chen/ })).toContainText('denied')

  // The list pages like every other.
  await expect(accounts(page).getByRole('row', { name: /Sam Okafor/ })).toHaveCount(0)
  await page.getByRole('button', { name: 'Load more' }).click()
  await expect(page.getByLabel('Remote setting for Sam Okafor')).toHaveValue('deny')
})

test('admin: devices filter by when they were last seen, and delete after a confirmation', async ({ page }) => {
  const state = await mockConsole(page, { permissions: remoteAdminPermissions })
  await page.goto('/console/admin/remote')
  const devices = adminDevices(page)
  for (const name of ['devbox', 'travel-laptop', 'old-runner']) await expect(devices.getByRole('row', { name: new RegExp(name) })).toBeVisible()

  // The viewer's local time (Asia/Taipei) is sent as the instant it means.
  await page.getByLabel('Last seen before', { exact: true }).fill('2026-11-21T00:00')
  await page.getByRole('button', { name: 'Apply', exact: true }).click()
  await expect(devices.getByRole('row', { name: /devbox/ })).toHaveCount(0)
  await expect(devices.getByRole('row', { name: /travel-laptop/ })).toBeVisible()
  expect(state.calls).toContain('GET /admin/remote/devices?seen_before=2026-11-20T16%3A00%3A00.000Z')

  const old = devices.getByRole('row', { name: /old-runner/ })
  await expect(old).toContainText('Alex Rivera')
  await expect(old).toContainText('revoked')
  await old.getByRole('button', { name: 'Delete' }).click()
  await expect(dialog(page)).toContainText('Revoke and delete old-runner of Alex Rivera?')
  await confirmIn(page, 'Delete')
  await expect(said(page, 'Deleted old-runner.')).toBeVisible()
  expect(state.calls).toContain('DELETE /admin/remote/devices/rd_old')
  await expect(old).toHaveCount(0)

  await page.getByRole('button', { name: 'Clear', exact: true }).click()
  await expect(devices.getByRole('row', { name: /devbox/ })).toBeVisible()
  await expect(page.getByLabel('Last seen before', { exact: true })).toHaveValue('')
})

// Every locale is typed against English, so a missing key fails the build;
// this checks what reaches the screen: the page in that language, no key
// names, no English left behind, and nothing wider than a phone.
const titles = {
  en: [redesignEn.remoteTitle, remoteEn.remotePairTitle, redesignEn.remoteAdminTitle],
  'zh-TW': [redesignZhTW.remoteTitle, remoteZhTW.remotePairTitle, redesignZhTW.remoteAdminTitle],
  ja: [redesignJa.remoteTitle, remoteJa.remotePairTitle, redesignJa.remoteAdminTitle],
} as const
const tables = { en: remoteEn, 'zh-TW': remoteZhTW, ja: remoteJa } as const
async function untranslated(page: Page, locale: keyof typeof tables, scope: Locator): Promise<string[]> {
  if (locale === 'en') return []
  const text = await scope.innerText()
  return Object.entries(remoteEn)
    .filter(([key, value]) => value.length >= 12 && !value.includes('{') && value !== tables[locale][key as keyof typeof remoteEn])
    .filter(([, value]) => text.includes(value))
    .map(([key]) => key)
}

for (const locale of ['en', 'zh-TW', 'ja'] as const) {
  test(`the Remote pages render in ${locale} at 390px without missing keys or overflow`, async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 })
    await seedAppearance(page, 'day', false, locale)
    await mockConsole(page, { permissions: remoteAdminPermissions })
    const routes = ['remote', 'remote/pair/rd_new', 'admin/remote']
    for (const [index, route] of routes.entries()) {
      await page.goto(`/console/${route}`)
      await expect(page.getByRole('heading', { level: 1 })).toHaveText(titles[locale][index])
      await expect(page.locator('html')).toHaveAttribute('lang', locale)
      await expect(page.locator('main .empty')).toHaveCount(0)
      const main = page.locator('main')
      expect(await main.innerText()).not.toMatch(/\b(remote|nav)[A-Z][A-Za-z]+\b/)
      expect(await untranslated(page, locale, main)).toEqual([])
      await noPageOverflow(page)
      await axe(page)
    }
    // The open question too: the longest sentence on these pages.
    await page.goto('/console/remote')
    await row(page, /web/).getByRole('button').click()
    await expect(dialog(page)).toContainText('https://shop-web.qalum.example.test')
    expect(await untranslated(page, locale, dialog(page))).toEqual([])
    await noPageOverflow(page)
  })
}

// --- adding, changing and removing a device's connections (RM-080..RM-082) ---

const createPath = (device: string) => `POST /me/remote/devices/${device}/connections`
const connPath = (method: 'PUT' | 'DELETE', device: string, conn: string) => `${method} /me/remote/devices/${device}/connections/${conn}`

test('without remote:configure changing connections is not offered, and the page says why', async ({ page }) => {
  const state = await mockConsole(page, { permissions: remoteUserPermissions })
  state.remote.devices[0].manage_connections = true
  await openRemote(page)
  await expect(page.getByText('This account does not hold the remote:configure permission')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Add connection…' })).toHaveCount(0)
  await expect(row(page, /User config \/ nas/).getByRole('button', { name: 'Edit…' })).toHaveCount(0)
})

test('with the device switch off changing connections is not offered, and the page says how to turn it on', async ({ page }) => {
  const state = await mockConsole(page, { permissions: remoteConfigurePermissions })
  await openRemote(page)
  await expect(device(page, 'rd_devbox')).toContainText('Run qalum remote manage on on devbox to allow it.')
  await expect(page.getByRole('button', { name: 'Add connection…' })).toHaveCount(0)
  await expect(row(page, /User config \/ nas/).getByRole('button', { name: 'Edit…' })).toHaveCount(0)
  await expect(page.getByText('This account does not hold the remote:configure permission')).toHaveCount(0)
  expect(state.calls.filter((c) => /^(PUT|DELETE) .*\/connections\/|^POST .*\/connections$/.test(c))).toEqual([])
})

test('a connection of the user config is added, edited and deleted from the device page', async ({ page }) => {
  const state = await mockConsole(page, { permissions: remoteConfigurePermissions })
  state.remote.devices[0].manage_connections = true
  await openRemote(page)
  const devbox = device(page, 'rd_devbox')
  // A local config's connection is never changed from here.
  await expect(row(page, /shop \/ web/).getByRole('button', { name: 'Edit…' })).toHaveCount(0)

  // Add.
  await devbox.getByRole('button', { name: 'Add connection…' }).click()
  const form = devbox.locator('form')
  await expect(form.getByRole('heading', { name: 'New connection on devbox' })).toBeVisible()
  await form.getByLabel('Name', { exact: true }).fill('api2')
  await form.getByLabel('Service port').fill('5001')
  await form.getByLabel('Restart policy').selectOption('always')
  await axe(page)
  await form.getByRole('button', { name: 'Save' }).click()
  await expect(devbox.getByTestId('remote-device-result-rd_devbox')).toContainText('Added api2 on devbox.')
  await expect(form).toHaveCount(0)
  const created = state.bodies.get(createPath('rd_devbox')) as { op_id: string; settings: Record<string, unknown> }
  expect(created.op_id).toMatch(uuid)
  expect(created.settings).toMatchObject({ name: 'api2', service_port: 5001, service_host: '', service_protocol: 'http', restart: 'always', app: '' })
  await expect(row(page, /User config \/ api2/)).toContainText('127.0.0.1:5001')

  // Edit: the form is the connection as saved, and the name cannot change.
  const nas = row(page, /User config \/ nas/)
  await nas.getByRole('button', { name: 'Edit…' }).click()
  await expect(form.getByRole('heading', { name: 'Edit nas on devbox' })).toBeVisible()
  await expect(form.getByLabel('Name', { exact: true })).toBeDisabled()
  await expect(form.getByLabel('Name', { exact: true })).toHaveValue('nas')
  await expect(form.getByLabel('Service host')).toHaveValue('192.168.1.20')
  await expect(form.getByLabel('Service port')).toHaveValue('5000')
  await expect(form.getByLabel('Restart policy')).toHaveValue('always')
  await form.getByLabel('Service host').fill('127.0.0.1')
  await form.getByRole('button', { name: 'Save' }).click()
  await expect(devbox.getByTestId('remote-device-result-rd_devbox')).toContainText('Saved nas on devbox.')
  const updated = state.bodies.get(connPath('PUT', 'rd_devbox', 'c_nas')) as { config_version: string; settings: Record<string, unknown> }
  expect(updated.config_version).toBe('v7')
  expect(updated.settings).toMatchObject({ name: 'nas', service_host: '127.0.0.1', service_port: 5000, app: 'nas', restart: 'always', service_sni: 'localhost' })

  // Delete asks first; cancelling sends nothing.
  const api2 = row(page, /User config \/ api2/)
  await api2.getByRole('button', { name: 'Delete…' }).click()
  await expect(dialog(page)).toContainText('Delete api2 from the user config of devbox?')
  await confirmIn(page, 'Cancel')
  expect(state.calls.filter((c) => c.startsWith('DELETE '))).toEqual([])
  await api2.getByRole('button', { name: 'Delete…' }).click()
  await confirmIn(page, 'Delete')
  await expect(devbox.getByTestId('remote-device-result-rd_devbox')).toContainText('Deleted api2 from devbox.')
  const deleted = state.bodies.get(connPath('DELETE', 'rd_devbox', 'c_api2')) as { op_id: string; config_version: string }
  expect(deleted.config_version).toBe('v1')
  await expect(row(page, /User config \/ api2/)).toHaveCount(0)
})

// Every code a device refuses a create, update or delete with (RM-081), and
// what the page says for it. Only invalid repeats the device's words, which
// quote the value it refused.
const configureRefusalsByCode: Array<[string, keyof typeof remoteEn]> = [
  ['manage_disabled', 'remoteManageDisabled'],
  ['connection_exists', 'remoteConnectionExists'],
  ['invalid', 'remoteInvalidSettings'],
  ['not_loopback', 'remoteNotLoopback'],
]

test('each refusal of a change a device names is said in the page\'s words', async ({ page }) => {
  const state = await mockConsole(page, { permissions: remoteConfigurePermissions })
  state.remote.devices[0].manage_connections = true
  await openRemote(page)
  const devbox = device(page, 'rd_devbox')
  await devbox.getByRole('button', { name: 'Add connection…' }).click()
  const form = devbox.locator('form')
  await form.getByLabel('Name', { exact: true }).fill('api2')
  await form.getByLabel('Service port').fill('5001')
  for (const [code, key] of configureRefusalsByCode) {
    const english = `the device's own sentence for ${code}`
    state.remote.configFailure = { code, message: english }
    await form.getByRole('button', { name: 'Save' }).click()
    await expect(form.getByRole('button', { name: 'Save' })).toBeEnabled()
    const text = fill(remoteEn[key], { device: 'devbox', name: 'api2', reason: english })
    await expect(devbox.getByTestId('remote-device-result-rd_devbox'), code).toContainText(text)
    if (code !== 'invalid') await expect(page.locator('.notice').filter({ hasText: english }), code).toHaveCount(0)
  }
})

test('a device refusing a change is said in words, and the form stays for another try', async ({ page }) => {
  const state = await mockConsole(page, { permissions: remoteConfigurePermissions })
  state.remote.devices[0].manage_connections = true
  state.remote.configFailure = { code: 'not_loopback', message: '10.0.0.5 is not this machine\'s loopback' }
  await openRemote(page)
  const devbox = device(page, 'rd_devbox')
  await devbox.getByRole('button', { name: 'Add connection…' }).click()
  const form = devbox.locator('form')
  await form.getByLabel('Name', { exact: true }).fill('far')
  await form.getByLabel('Service host').fill('10.0.0.5')
  await form.getByLabel('Service port').fill('80')
  await form.getByRole('button', { name: 'Save' }).click()
  await expect(devbox.getByTestId('remote-device-result-rd_devbox'))
    .toContainText('devbox refused far: a connection saved from this console may only forward to devbox itself')
  await expect(form).toBeVisible()

  // An existing name is refused by the server before the device is asked.
  state.remote.configFailure = null
  await form.getByLabel('Name', { exact: true }).fill('nas')
  await form.getByLabel('Service host').fill('')
  await form.getByRole('button', { name: 'Save' }).click()
  await expect(devbox.getByTestId('remote-device-result-rd_devbox')).toContainText('devbox already has a connection named nas')
})
