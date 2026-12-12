import { test, expect } from '@playwright/test'
import AxeBuilder from '@axe-core/playwright'
import { adminPermissions, anotherUser, apiKey, capture, chooseAppearance, connections, currentPassword, freezeVisualTime, mockConsole, noPageOverflow, principal, readerPermissions, seedAppearance, userPermissions } from './fixtures'

const pages = [
  ['overview', 'Overview'], ['mine', 'My tunnels'], ['devices/approve', 'Approve device sign-in'],
  ['credentials', 'Device & API keys'], ['access/users', 'Users & access'], ['access/users/person-2', 'Users & access'],
  ['access/pending', 'Users & access'], ['access/roles', 'Users & access'], ['connections', 'Live connections'], ['sessions', 'Session history'],
  ['account', 'Account & password'], ['audit', 'Audit log'],
] as const

for (const phase of ['dawn', 'day', 'dusk', 'night'] as const) {
  test(`every console page uses ${phase}`, async ({ page }) => {
    const errors: string[] = []
    page.on('pageerror', (error) => errors.push(error.message))
    await seedAppearance(page, phase)
    await mockConsole(page)
    for (const [route, heading] of pages) {
      await page.goto(`/console/${route}`)
      await expect(page.getByRole('heading', { name: heading, exact: true, level: 1 })).toBeVisible()
      await expect(page.locator('html')).toHaveAttribute('data-daylight', phase)
      await expect(page.locator('main')).toBeVisible()
      await noPageOverflow(page)
    }
    expect(errors).toEqual([])
  })
}

test('ordinary users see their own overview and no administrator routes', async ({ page }) => {
  const state = await mockConsole(page, { permissions: userPermissions })
  await seedAppearance(page)
  await page.goto('/console/overview')
  await expect(page.getByRole('heading', { name: 'Overview', exact: true })).toBeVisible()
  await expect(page.locator('nav').getByRole('link', { name: 'Overview', exact: true })).toBeVisible()
  await expect(page.locator('nav').getByRole('link', { name: /^Users & access/ })).toHaveCount(0)
  expect(state.calls.some((call) => call.includes('/admin/'))).toBeFalsy()
  await page.goto('/console/access/users')
  await expect(page).toHaveURL(/\/console\/mine$/)
  await expect(page.getByRole('heading', { name: 'My tunnels', exact: true })).toBeVisible()
})

// The shell renders as soon as a principal exists, and the overview decides
// what to show while it sets up. Signing in used to publish the principal
// before /me had answered, so the overview came up with no permissions: no
// summaries and no recent connections until the next reload.
test('signing in opens an overview that already knows what the account may see', async ({ page }) => {
  await mockConsole(page, { signedIn: false })
  await page.route('**/v1/console/me', async (route) => { await new Promise((done) => setTimeout(done, 300)); await route.fallback() })
  await seedAppearance(page)
  await page.goto('/console/overview')
  await page.locator('input[autocomplete="username"]').fill('morgan')
  await page.locator('input[autocomplete="current-password"]').fill('test-password')
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  await expect(page.getByRole('heading', { name: 'Overview', exact: true })).toBeVisible()
  await expect(page.locator('.overview-metrics .metric')).toHaveCount(2)
  await expect(page.getByRole('heading', { name: 'Recent connections', exact: true })).toBeVisible()
  await expect(page.getByText(connections[3].public_host, { exact: true })).toBeVisible()
})

test('read-only permissions hide each mutation even when the principal says admin', async ({ page }) => {
  await mockConsole(page, { permissions: readerPermissions })
  await seedAppearance(page)
  await page.goto('/console/access/users')
  await expect(page.getByRole('link', { name: 'Alex Rivera', exact: true })).toBeVisible()
  for (const name of ['New user', 'Suspend', 'Resume', 'Make admin', 'Remove admin', 'Delete', 'Edit']) {
    await expect(page.getByRole('button', { name, exact: true })).toHaveCount(0)
  }
  await page.goto('/console/connections')
  await expect(page.getByText(connections[0].public_host, { exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Close', exact: true })).toHaveCount(0)
  await page.goto('/console/credentials?tab=api')
  await expect(page.getByRole('heading', { name: 'API keys', exact: true })).toBeVisible()
  for (const name of ['Create', 'Revoke', 'Unlink']) await expect(page.getByRole('button', { name, exact: true })).toHaveCount(0)
})

test("a user's details list their device keys and API keys, each revocable on that user's route", async ({ page }) => {
  // The panel used to read the credential table AUTH-001 replaced, and
  // showed no devices for an account whose own page listed its key.
  const state = await mockConsole(page)
  await seedAppearance(page)
  await page.goto('/console/access/users')
  await page.getByRole('link', { name: 'Alex Rivera', exact: true }).click()
  const detail = page.locator('#user-detail')
  await expect(detail.getByText('API keys', { exact: true }).first()).toBeVisible()
  const devices = detail.getByTestId('user-device-keys')
  await expect(devices).toContainText('Studio Mac')
  await expect(devices).toContainText('studio-mac · device-1')
  await expect(devices).toContainText('connected')
  const apiKeys = detail.getByTestId('user-api-keys')
  await expect(apiKeys).toContainText('Deploy runner')
  await expect(apiKeys).toContainText('idle')
  expect(state.calls).toContain('GET /admin/users/person-2/devicekeys')
  expect(state.calls).toContain('GET /admin/users/person-2/apikeys')

  await devices.getByRole('button', { name: 'Revoke', exact: true }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Revoke', exact: true }).click()
  await expect(page.getByText('Revoked Studio Mac.', { exact: true })).toBeVisible()
  expect(state.calls).toContain('DELETE /admin/users/person-2/devicekeys/device-1')
  await apiKeys.getByRole('button', { name: 'Revoke', exact: true }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Revoke', exact: true }).click()
  await expect(page.getByText('Revoked Deploy runner.', { exact: true })).toBeVisible()
  expect(state.calls).toContain('DELETE /admin/users/person-2/apikeys/api-1')
  expect((await new AxeBuilder({ page }).include('#user-detail').analyze()).violations).toEqual([])
})

test('an account renames itself and changes its password on the account page', async ({ page }) => {
  const state = await mockConsole(page, { permissions: userPermissions })
  await seedAppearance(page)
  await page.goto('/console/overview')
  await page.locator('nav').getByRole('link', { name: 'Account & password', exact: true }).click()
  await expect(page.getByRole('heading', { name: 'Account & password', exact: true, level: 1 })).toBeVisible()
  await expect(page.getByText('morgan · local', { exact: true })).toBeVisible()

  const name = page.getByLabel('Display name', { exact: true })
  await expect(name).toHaveValue(principal.display_name)
  await name.fill('  Morgan Lee  ')
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.getByText('Display name changed to Morgan Lee.', { exact: true })).toBeVisible()
  expect(state.bodies.get('PATCH /me')).toEqual({ display_name: 'Morgan Lee' })
  // The navigation shows the account by the name it now has.
  await expect(page.locator('nav').getByText('Morgan Lee', { exact: true })).toBeVisible()

  const current = page.getByLabel('Current password', { exact: true })
  const next = page.getByLabel('New password', { exact: true })
  const again = page.getByLabel('New password again', { exact: true })
  const change = page.getByRole('button', { name: 'Change password', exact: true })
  // The rule is stated beside the field and enforced before any request.
  await expect(next).toHaveAccessibleDescription('At least 8 characters.')
  await current.fill(currentPassword)
  await next.fill('short')
  await again.fill('short')
  await change.click()
  expect(state.calls).not.toContain('POST /me/password')
  await current.fill(currentPassword)
  await next.fill('a-new-passphrase')
  await again.fill('a-different-one')
  await change.click()
  await expect(page.getByText('The two new passwords are not the same.', { exact: true })).toBeVisible()
  expect(state.calls).not.toContain('POST /me/password')

  await current.fill('not-it')
  await again.fill('a-new-passphrase')
  await change.click()
  await expect(page.getByText('The current password is not correct.', { exact: true })).toBeVisible()
  // A wrong password is 403: the session stays, nobody is sent to sign in.
  await expect(page.getByRole('heading', { name: 'Account & password', exact: true, level: 1 })).toBeVisible()

  await current.fill(currentPassword)
  await change.click()
  await expect(page.getByText('Password changed. 2 other console sessions were signed out.', { exact: true })).toBeVisible()
  expect(state.bodies.get('POST /me/password')).toEqual({ current_password: currentPassword, new_password: 'a-new-passphrase' })
  await expect(current).toHaveValue('')
  await expect(next).toHaveValue('')
  expect((await new AxeBuilder({ page }).include('main').analyze()).violations).toEqual([])
})

test('the only sign-in of an account without a password is not offered for unlinking', async ({ page }) => {
  // The server refuses it, and such an account can neither set a password nor
  // bind another provider, so the button could only ever fail.
  await mockConsole(page, { noPassword: true })
  await seedAppearance(page)
  await page.goto('/console/credentials?tab=identities')
  await expect(page.getByText('This is the only way to sign in to this account, so it cannot be unlinked.', { exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Unlink', exact: true })).toHaveCount(0)
})

test('an account with a password may still unlink its one sign-in', async ({ page }) => {
  await mockConsole(page)
  await seedAppearance(page)
  await page.goto('/console/credentials?tab=identities')
  await expect(page.getByRole('button', { name: 'Unlink', exact: true })).toBeVisible()
  await expect(page.getByText('This is the only way to sign in to this account, so it cannot be unlinked.', { exact: true })).toHaveCount(0)
})

test('a sign-in reads as its provider and a shortened subject, with the full values in the title', async ({ page }) => {
  // Providers commonly issue a 64-character hashed subject, and the issuer is
  // a URL nobody chose: the users list printed both in full and the line ran
  // past the row. The provider's display name is what the login page shows.
  const hashed = '307141f11b687cc17f4ab06728445bee5036b624be7b6baac1930697fec4f724'
  const issuer = 'https://authentik.example.test/application/o/qalum/'
  const created = '2026-09-10T01:30:00Z'
  const named = { id: 'identity-2', issuer, provider: 'Company SSO', subject: hashed, created_at: created }
  // Its provider was deleted, so there is no name and the issuer stands in.
  const orphan = { id: 'identity-3', issuer: 'https://retired.example.test', subject: 'kept-short', created_at: created }
  const external = { ...anotherUser, id: 'person-3', issuer: '', subject: '', display_name: 'ko_ko', identities: [named] }
  const retired = { ...anotherUser, id: 'person-4', issuer: '', subject: '', display_name: 'old_hand', identities: [orphan] }
  await mockConsole(page)
  await seedAppearance(page)
  const json = (body: unknown) => (route: import('@playwright/test').Route) => route.fulfill({ json: body })
  await page.route((url) => url.pathname === '/v1/console/admin/users', json({ users: [principal, external, retired], next_cursor: '' }))
  await page.route((url) => url.pathname === '/v1/console/admin/users/pending', json({ pending: [{ ...external, created_at: created }] }))
  await page.route((url) => url.pathname === '/v1/console/me/identities', json({ identities: [named] }))

  await page.goto('/console/access/users')
  const line = page.getByText('307141f1…f724 · Company SSO', { exact: true })
  await expect(line).toBeVisible()
  await expect(line).toHaveAttribute('title', `${hashed} · ${issuer}`)
  await expect(page.getByText('kept-short · https://retired.example.test', { exact: true })).toBeVisible()
  await expect(page.getByText(hashed)).toHaveCount(0)
  await expect(page.getByText(issuer)).toHaveCount(0)
  await noPageOverflow(page)

  await page.goto('/console/access/pending')
  await expect(page.getByText('307141f1…f724', { exact: true })).toHaveAttribute('title', hashed)
  await expect(page.getByText('Company SSO', { exact: true })).toHaveAttribute('title', issuer)

  await page.goto('/console/credentials?tab=identities')
  await expect(page.getByText('307141f1…f724', { exact: true })).toHaveAttribute('title', hashed)
  await expect(page.getByText('Company SSO', { exact: true })).toHaveAttribute('title', issuer)
  await page.getByRole('button', { name: 'Unlink', exact: true }).click()
  await expect(page.getByRole('dialog')).toContainText('Unlink 307141f1…f724 · Company SSO?')
  await page.getByRole('dialog').getByRole('button', { name: 'Cancel', exact: true }).click()
})

test('an account that signs in through an identity provider is offered no password form', async ({ page }) => {
  await mockConsole(page, { permissions: userPermissions, noPassword: true })
  await seedAppearance(page)
  await page.goto('/console/account')
  await expect(page.getByText('This account signs in through an identity provider and has no password here.', { exact: true })).toBeVisible()
  await expect(page.getByLabel('Current password', { exact: true })).toHaveCount(0)
  await expect(page.getByLabel('Display name', { exact: true })).toBeVisible()
})

test("an administrator edits a user's display name and sets their password from the details", async ({ page }) => {
  const state = await mockConsole(page)
  await seedAppearance(page)
  await page.goto('/console/access/users')
  await page.getByRole('link', { name: 'Alex Rivera', exact: true }).click()
  const detail = page.locator('#user-detail')
  const edit = detail.getByRole('button', { name: 'Edit', exact: true })
  await expect(edit).toHaveAttribute('aria-expanded', 'false')
  await edit.click()
  await expect(detail.getByRole('button', { name: 'Close editing', exact: true })).toHaveAttribute('aria-expanded', 'true')

  const panel = detail.locator('#user-edit')
  await panel.getByLabel('Display name', { exact: true }).fill('Alex R.')
  await panel.getByRole('button', { name: 'Save', exact: true }).click()
  // The mock answers with the stored principal, so the notice names it.
  await expect(page.getByText(`Renamed to ${anotherUser.display_name}.`, { exact: true })).toBeVisible()
  expect(state.bodies.get('PATCH /admin/users/person-2')).toEqual({ display_name: 'Alex R.' })

  await panel.getByLabel('New password', { exact: true }).fill('set-for-alex')
  await panel.getByLabel('New password again', { exact: true }).fill('set-for-alex')
  await panel.getByRole('button', { name: 'Set password', exact: true }).click()
  // Signing somebody out everywhere is confirmed first, and cancel sends nothing.
  await page.getByRole('dialog').getByRole('button', { name: 'Cancel', exact: true }).click()
  expect(state.calls).not.toContain('PUT /admin/users/person-2/password')
  await panel.getByRole('button', { name: 'Set password', exact: true }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Set password', exact: true }).click()
  await expect(page.getByText('Password set for Alex Rivera. 1 console sessions were signed out.', { exact: true })).toBeVisible()
  expect(state.bodies.get('PUT /admin/users/person-2/password')).toEqual({ new_password: 'set-for-alex' })
  expect((await new AxeBuilder({ page }).include('#user-detail').analyze()).violations).toEqual([])
})

test('an initial error does not claim empty data and retry restores the list', async ({ page }) => {
  const state = await mockConsole(page)
  state.failures.set('/admin/users', 503)
  await page.goto('/console/access/users')
  await expect(page.getByRole('alert')).toContainText('Test service unavailable')
  await expect(page.getByText('No users match this filter.')).toHaveCount(0)
  await expect(page.getByRole('link', { name: 'Alex Rivera', exact: true })).toHaveCount(0)
  state.failures.delete('/admin/users')
  await page.getByRole('button', { name: 'Retry', exact: true }).click()
  await expect(page.getByRole('link', { name: 'Alex Rivera', exact: true })).toBeVisible()
})

test('failed refresh keeps successful data and marks it stale', async ({ page }) => {
  const state = await mockConsole(page)
  await page.goto('/console/connections')
  await expect(page.getByText(connections[0].public_host, { exact: true })).toBeVisible()
  state.failures.set('/admin/connections', 503)
  await page.getByRole('button', { name: 'Refresh', exact: true }).click()
  await expect(page.getByRole('alert')).toContainText('Test service unavailable')
  await expect(page.getByText('Showing the last successful result.', { exact: false })).toBeVisible()
  await expect(page.getByText(connections[0].public_host, { exact: true })).toBeVisible()
  state.failures.delete('/admin/connections')
  await page.getByRole('button', { name: 'Retry', exact: true }).click()
  await expect(page.getByText('Showing the last successful result.', { exact: false })).toHaveCount(0)
})

test('an expired session returns to sign-in while retaining appearance', async ({ page }) => {
  const state = await mockConsole(page)
  await seedAppearance(page, 'dusk')
  await page.goto('/console/connections')
  await expect(page.getByText(connections[0].public_host, { exact: true })).toBeVisible()
  state.signedIn = false
  state.failures.set('/admin/connections', 401)
  await page.getByRole('button', { name: 'Refresh', exact: true }).click()
  await expect(page.locator('input[autocomplete="username"]')).toBeVisible()
  await expect(page.locator('html')).toHaveAttribute('data-daylight', 'dusk')
})

test('danger confirmation initially focuses cancel and Escape restores the trigger', async ({ page }) => {
  const state = await mockConsole(page)
  await page.goto('/console/connections')
  const close = page.getByRole('button', { name: 'Close', exact: true }).first()
  await close.click()
  const dialog = page.getByRole('dialog')
  await expect(dialog).toBeVisible()
  await expect(dialog.getByRole('button', { name: 'Cancel', exact: true })).toBeFocused()
  await page.keyboard.press('Escape')
  await expect(dialog).not.toBeVisible()
  await expect(close).toBeFocused()
  expect(state.calls.filter((call) => call.includes('/close'))).toHaveLength(0)
  await close.click()
  await dialog.getByRole('button', { name: 'Cancel', exact: true }).click()
  await expect(close).toBeFocused()
  expect(state.calls.filter((call) => call.includes('/close'))).toHaveLength(0)
})

test('one-time key survives a failed list refresh and can be copied', async ({ page, context }) => {
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  const state = await mockConsole(page)
  state.failKeysAfterCreate = true
  await page.goto('/console/credentials?tab=api')
  await expect(page.getByText(apiKey.label, { exact: true })).toBeVisible()
  await page.locator('form.newkey input').fill('CI runner')
  await page.locator('form.newkey').getByRole('button', { name: 'Create', exact: true }).click()
  const region = page.getByRole('region', { name: 'Copy this now — it is not shown again.' })
  await expect(region).toContainText('pt_test_ONCE_ONLY_secret_4xZ')
  await expect(page.getByRole('alert')).toContainText('Test service unavailable')
  await region.getByRole('button', { name: 'Copy API key', exact: true }).click()
  await expect(region.getByRole('button', { name: 'Copied', exact: true })).toBeVisible()
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe('pt_test_ONCE_ONLY_secret_4xZ')
  await chooseAppearance(page, 'night')
  await expect(region).toContainText('pt_test_ONCE_ONLY_secret_4xZ')
  await expect(page.locator('form.newkey').getByRole('button', { name: 'Create', exact: true })).toBeDisabled()
  expect(await page.evaluate(() => JSON.stringify({ ...localStorage }))).not.toContain('pt_test_ONCE_ONLY')
})

test('a live tunnel links to its URL in a new tab and copies that URL', async ({ page, context }) => {
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  await mockConsole(page)
  // Every view of a live tunnel draws the same address: the administrator's
  // table, the owner's, and the overview's latest three (docs, api, preview).
  for (const [route, conn] of [['connections', connections[1]], ['mine', connections[2]], ['overview', connections[3]]] as const) {
    await page.goto(`/console/${route}`)
    const url = `https://${conn.public_host}`
    const row = page.getByRole('row').filter({ hasText: conn.public_host })
    const link = row.getByRole('link', { name: `${conn.public_host} (opens in a new tab)`, exact: true })
    await expect(link).toHaveAttribute('href', url)
    await expect(link).toHaveAttribute('target', '_blank')
    await expect(link).toHaveAttribute('rel', 'noopener noreferrer')
    await row.getByRole('button', { name: `Copy the URL of ${conn.public_host}`, exact: true }).click()
    await expect(row.getByRole('button', { name: 'Copied', exact: true })).toBeVisible()
    expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(url)
  }
})

test('a tunnel without a usable public host shows it as text, with nothing to open or copy', async ({ page }) => {
  await mockConsole(page)
  // No tunnel domain configured: the server omits public_host and the prefix
  // is all there is. A value that is more than a host never becomes a link.
  const bare = { ...connections[0], public_host: undefined }
  const odd = { ...connections[1], public_host: `${connections[1].public_host}/elsewhere` }
  await page.route('**/admin/connections', (route) => route.fulfill({ json: { node: 'harbor-tpe-01', connections: [bare, odd], poll_interval_seconds: 60 } }))
  for (const route of ['connections', 'overview']) {
    await page.goto(`/console/${route}`)
    // The overview also has a prefix column; the address cell is the code.
    await expect(page.getByRole('table').locator('code').getByText(bare.prefix, { exact: true })).toBeVisible()
    await expect(page.getByText(odd.public_host, { exact: true })).toBeVisible()
    await expect(page.getByRole('table').getByRole('link')).toHaveCount(0)
    await expect(page.getByRole('button', { name: /^Copy the URL of / })).toHaveCount(0)
  }
})

test('a long public host gives way instead of squeezing the counters and Close', async ({ page }) => {
  // A real staging host is this long. It used to narrow every other column to
  // its minimum: "1h 0m" broke at the space and "關閉" stacked one character
  // per line.
  await seedAppearance(page, 'day', false, 'zh-TW')
  await mockConsole(page)
  const host = 'web-demo.tunnel.qalum.staging.developers-homelab.example.test'
  await page.route('**/admin/connections', (route) => route.fulfill({ json: { node: 'harbor-tpe-01', connections: [{ ...connections[0], public_host: host }], poll_interval_seconds: 60 } }))
  await page.goto('/console/connections')
  const row = page.getByRole('row').filter({ hasText: host })
  const close = await row.getByRole('button', { name: '關閉', exact: true }).boundingBox()
  const copy = await row.getByRole('button', { name: `複製 ${host} 的網址`, exact: true }).boundingBox()
  expect(close!.height).toBe(copy!.height)
  const lines = await row.locator('td.num').evaluateAll((cells) => cells.map((cell) => {
    const range = document.createRange()
    range.selectNodeContents(cell)
    return range.getClientRects().length
  }))
  expect(lines).toEqual([1, 1, 1])
})

test('slow device approval and role changes reject duplicate submissions', async ({ page }) => {
  const state = await mockConsole(page)
  let release!: () => void
  let hold = new Promise<void>((resolve) => { release = resolve })
  let mutations = 0
  await page.route('**/device/pending/*/approve', async (route) => { mutations++; await hold; await route.fulfill({ json: { device_key: { id: 'approved-1' } } }) })
  await page.goto('/console/devices/approve?handle=pending-device-1')
  const approve = page.getByRole('button', { name: 'Approve', exact: true })
  await approve.click()
  await expect(page.locator('button[disabled]').filter({ hasText: /Working|Approve/ }).first()).toBeVisible()
  expect(mutations).toBe(1)
  release()
  await expect(page.getByText('Approved as device key approved-1.', { exact: true })).toBeVisible()
  await page.goto('/console/access/users/person-2')
  hold = new Promise<void>((resolve) => { release = resolve })
  await page.route('**/admin/users/person-2/roles', async (route) => { mutations++; await hold; await route.fulfill({ json: { principal: {}, roles: ['admin', 'user'] } }) })
  const admin = page.getByRole('checkbox', { name: 'admin — Alex Rivera', exact: true })
  try {
    // A pending grant deliberately keeps the last server-confirmed value.
    await admin.click()
    await expect(admin).not.toBeChecked()
    await expect(admin).toBeDisabled()
    await expect(page.getByRole('checkbox', { name: 'user — Alex Rivera', exact: true })).toBeDisabled()
    expect(mutations).toBe(2)
  } finally { release() }
  await expect(admin).toBeEnabled()
  expect(state.calls.some((call) => call.startsWith('GET /admin/roles'))).toBeTruthy()
})

test('empty queues and lists are explicit settled states', async ({ page }) => {
  await mockConsole(page, { empty: true })
  for (const [route, message] of [['access/users', 'No users match this filter.'], ['access/pending', 'Nothing is waiting for approval.'], ['connections', 'No tunnels are open on this node.'], ['devices/approve', 'Open the link qalum login printed on your machine to approve it here.'], ['devices/approve?handle=pending-device-1', 'Nothing is waiting under this link: it has expired or was already answered. Run qalum login again.'], ['sessions', 'No sessions recorded.'], ['audit', 'No records match.']] as const) {
    await page.goto(`/console/${route}`)
    await expect(page.getByText(message, { exact: true })).toBeVisible()
    await expect(page.getByRole('alert')).toHaveCount(0)
  }
})

test('pagination disables duplicate loads and appearance preserves the current filter', async ({ page }) => {
  await mockConsole(page)
  let release!: () => void
  const hold = new Promise<void>((resolve) => { release = resolve })
  let paginationCalls = 0
  await page.route('**/admin/users?*', async (route) => {
    const url = new URL(route.request().url())
    if (url.searchParams.has('cursor')) {
      paginationCalls++
      await hold
      await route.fulfill({ json: { users: [anotherUser], next_cursor: '' } })
    } else await route.fulfill({ json: { users: [principal], next_cursor: 'page-two' } })
  })
  await page.goto('/console/access/users')
  await page.locator('#users-status-filter').selectOption('active')
  await expect(page.getByRole('button', { name: 'Load more', exact: true })).toBeVisible()
  await chooseAppearance(page, 'dawn')
  await expect(page.locator('#users-status-filter')).toHaveValue('active')
  await page.getByRole('button', { name: 'Load more', exact: true }).click()
  await expect(page.locator('.more button')).toBeDisabled()
  expect(paginationCalls).toBe(1)
  release()
  await expect(page.getByRole('link', { name: 'Alex Rivera', exact: true })).toBeVisible()
  await expect(page.locator('.more button')).toHaveCount(0)
})

test('overview respects the server polling interval and never overlaps connection requests', async ({ page }) => {
  // An installed clock keeps flowing with real time, so the round trips after
  // the first poll would count against the interval. Pausing before the page
  // schedules its timer leaves fastForward as the only thing that moves time.
  await page.clock.install({ time: new Date('2026-09-10T11:59:59+08:00') })
  await page.clock.pauseAt(new Date('2026-09-10T12:00:00+08:00'))
  // The route handler hears of a request a moment after the page sends it, so
  // a count taken there right after fastForward can miss one that should not
  // exist. A poll calls fetch synchronously, so the page's own count is exact.
  await page.addInitScript(() => {
    const send = window.fetch
    Object.assign(window, { connectionFetches: 0 })
    window.fetch = (input, init) => {
      if (String(input).endsWith('/admin/connections')) (window as unknown as { connectionFetches: number }).connectionFetches++
      return send(input, init)
    }
  })
  const fetches = () => page.evaluate(() => (window as unknown as { connectionFetches: number }).connectionFetches)
  await mockConsole(page, { pollSeconds: 2 })
  await page.goto('/console/overview')
  await expect(page.getByText('harbor-tpe-01', { exact: false }).first()).toBeVisible()
  expect(await fetches()).toBe(1)
  let release!: () => void
  const hold = new Promise<void>((resolve) => { release = resolve })
  await page.route('**/admin/connections', async (route) => {
    await hold
    await route.fulfill({ json: { node: 'harbor-tpe-01', connections, poll_interval_seconds: 2 } })
  })
  await page.clock.fastForward(1900)
  expect(await fetches()).toBe(1)
  await page.clock.fastForward(200)
  expect(await fetches()).toBe(2)
  await page.clock.fastForward(6000)
  expect(await fetches()).toBe(2)
  release()
  await expect(page.getByText('harbor-tpe-01', { exact: false }).first()).toBeVisible()
})

test('OIDC link page remains anonymous and offers the configured account flow', async ({ page }) => {
  await seedAppearance(page, 'day')
  await mockConsole(page, { signedIn: false })
  await page.goto('/console/link')
  await expect(page.getByRole('heading', { name: 'This sign-in is not recognised', exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Link to this account', exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Create an account', exact: true })).toBeVisible()
  await noPageOverflow(page)
})

test('the OIDC link page names the provider and shortens the subject, with the full values in the title', async ({ page }) => {
  // It said "You signed in as <64-character hash> at <issuer URL>" right
  // after the person clicked a button with the provider's name on it.
  const hashed = '307141f11b687cc17f4ab06728445bee5036b624be7b6baac1930697fec4f724'
  const issuer = 'https://authentik.example.test/application/o/qalum/'
  let pending: Record<string, unknown> = { issuer, provider: 'Company SSO', subject: hashed, can_create: true }
  await seedAppearance(page)
  await mockConsole(page, { signedIn: false })
  await page.route('**/v1/console/auth/oidc/pending', (route) => route.fulfill({ json: pending }))

  await page.goto('/console/link')
  const intro = page.getByText('You signed in as 307141f1…f724 at Company SSO, which is not yet linked to an account here.', { exact: true })
  await expect(intro).toBeVisible()
  await expect(intro).toHaveAttribute('title', `${hashed} · ${issuer}`)

  // The provider was removed since the callback: the issuer is all there is.
  pending = { issuer, subject: 'short-sub', can_create: true }
  await page.reload()
  await expect(page.getByText(`You signed in as short-sub at ${issuer}, which is not yet linked to an account here.`, { exact: true })).toBeVisible()
})

for (const width of [390, 768, 1440]) {
  for (const locale of ['en', 'zh-TW', 'ja']) {
    test(`${width}px and ${locale} retain readable navigation and all page content`, async ({ page }, testInfo) => {
      await freezeVisualTime(page)
      await page.setViewportSize({ width, height: 950 })
      await seedAppearance(page, 'dawn', false, locale)
      await mockConsole(page)
      for (const [route] of pages) {
        await page.goto(`/console/${route}`)
        await expect(page.locator('h1')).toBeVisible()
        await expect(page.locator('html')).toHaveAttribute('lang', locale)
        await noPageOverflow(page)
      }
      await page.goto('/console/overview')
      await expect(page.locator('h1')).toBeVisible()
      await capture(page, testInfo, `overview-${width}-${locale}`)
      await page.getByTestId('appearance-trigger').click()
      await noPageOverflow(page)
      const result = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa']).analyze()
      expect(result.violations, JSON.stringify(result.violations, null, 2)).toEqual([])
    })
  }
}

test('keyboard drawer traps focus, closes on Escape, and returns focus to Menu', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await seedAppearance(page)
  await mockConsole(page)
  await page.goto('/console/overview')
  const menu = page.getByRole('button', { name: 'Menu', exact: true })
  await menu.focus()
  await page.keyboard.press('Enter')
  await expect(menu).toHaveAttribute('aria-expanded', 'true')
  for (let index = 0; index < 18; index++) {
    await page.keyboard.press('Tab')
    expect(await page.evaluate(() => !!document.activeElement?.closest('#nav'))).toBeTruthy()
  }
  await page.keyboard.press('Escape')
  await expect(menu).toHaveAttribute('aria-expanded', 'false')
  await expect(menu).toBeFocused()
})

test('200% desktop zoom equivalent retains content and keyboard access', async ({ page }, testInfo) => {
  await freezeVisualTime(page)
  // A 1440x1000 physical viewport at 200% has a 720x500 CSS viewport.
  // Device emulation exercises reflow and media queries, unlike CSS zoom.
  await page.setViewportSize({ width: 720, height: 500 })
  await seedAppearance(page, 'dusk')
  await mockConsole(page, { permissions: adminPermissions })
  for (const [route] of pages) {
    await page.goto(`/console/${route}`)
    await expect(page.locator('h1')).toBeVisible()
    await noPageOverflow(page)
  }
  await page.goto('/console/overview')
  await expect(page.locator('h1')).toBeVisible()
  await capture(page, testInfo, 'overview-200-percent')
  await expect(page.getByRole('button', { name: 'Menu', exact: true })).toBeVisible()
})
