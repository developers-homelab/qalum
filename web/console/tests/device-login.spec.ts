import { test, expect } from '@playwright/test'
import AxeBuilder from '@axe-core/playwright'
import { mockConsole, pendingDevice, seedAppearance } from './fixtures'

// device-login.spec.ts covers what the approval page says about a login and
// what it lets the person do about it (AUTH-025..AUTH-027), and the account
// setting that asks for a confirmation code.

test.beforeEach(async ({ page }) => {
  await seedAppearance(page)
})

test('the approval page names the account the machine will be bound to and where the login came from', async ({ page }) => {
  await mockConsole(page)
  await page.goto('/console/devices/approve?handle=pending-device-1')
  await expect(page.getByText('Approving binds this machine to Morgan Chen.', { exact: false })).toBeVisible()
  await expect(page.getByText(/This login was started from 192\.0\.2\.12/)).toBeVisible()
  // Same address: nothing is said about it, least of all that it is safe.
  await expect(page.getByRole('alert')).toHaveCount(0)
})

test('a login from another network is called out, and the page says to reject it', async ({ page }) => {
  await mockConsole(page)
  await page.route('**/v1/console/device/pending/pending-device-1', (route) =>
    route.fulfill({ json: { pending: { ...pendingDevice, client_address: '203.0.113.9' } } }))
  await page.goto('/console/devices/approve?handle=pending-device-1')
  const warning = page.getByRole('alert')
  await expect(warning).toContainText('This login came from 203.0.113.9, not from the network you are on (192.0.2.12)')
  await expect(warning).toContainText('reject it')
  const results = await new AxeBuilder({ page }).include('main').analyze()
  expect(results.violations).toEqual([])
})

test('signing out to switch accounts keeps the login link', async ({ page }) => {
  const state = await mockConsole(page)
  await page.goto('/console/devices/approve?handle=pending-device-1')
  await page.getByRole('button', { name: 'Not the right account? Sign out' }).click()
  await expect(page.getByLabel('Username')).toBeVisible()
  expect(state.calls).toContain('POST /auth/logout')
  expect(new URL(page.url()).searchParams.get('handle')).toBe('pending-device-1')
})

test('an account without devicekeys:create is told so instead of offered approve, and can still reject', async ({ page }) => {
  // Approving and pasting make a key; the server refuses both without the
  // permission, so the page offers neither. Rejecting makes nothing.
  const state = await mockConsole(page, { permissions: ['devicekeys:read', 'devicekeys:revoke'] })
  await page.goto('/console/devices/approve?handle=pending-device-1')
  await expect(page.getByTestId('approval-not-permitted')).toContainText('does not hold the devicekeys:create permission')
  await expect(page.getByRole('button', { name: 'Approve', exact: true })).toHaveCount(0)
  await expect(page.getByText('Paste a public key instead')).toHaveCount(0)
  await page.getByRole('button', { name: 'Reject', exact: true }).click()
  await expect(page.getByText('Rejected.', { exact: false })).toBeVisible()
  expect(state.calls).toContain('POST /device/pending/pending-device-1/reject')
  expect(state.calls.filter((c) => c.endsWith('/approve') || c === 'POST /device/manual')).toEqual([])
  const results = await new AxeBuilder({ page }).include('main').analyze()
  expect(results.violations).toEqual([])
})

test('an approval lands on My credentials, where the key can be revoked on the spot', async ({ page }) => {
  const state = await mockConsole(page)
  await page.route('**/v1/console/device/pending/*/approve', (route) =>
    route.fulfill({ json: { device_key: { id: 'approved-1', kind: 'device', fingerprint: 'SHA256:x', created_at: '2026-10-30T00:00:00Z' } } }))
  await page.goto('/console/devices/approve?handle=pending-device-1')
  await page.getByRole('button', { name: 'Approve', exact: true }).click()
  await expect(page).toHaveURL(/\/console\/credentials$/)
  await expect(page.getByRole('heading', { name: 'Device & API keys', level: 1 })).toBeVisible()
  await expect(page.getByText('Approved as device key approved-1.', { exact: true })).toBeVisible()
  await expect(page.getByText('Did not start this login yourself?', { exact: false })).toBeVisible()
  const results = await new AxeBuilder({ page }).include('.undo').analyze()
  expect(results.violations).toEqual([])
  await page.getByRole('button', { name: 'Revoke this key' }).click()
  await expect(page.getByText('Revoked device key approved-1.', { exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Revoke this key' })).toHaveCount(0)
  expect(state.calls).toContain('DELETE /me/devicekeys/approved-1')
})

test('the revoke-now offer is made once, and a link cannot make it', async ({ page }) => {
  await mockConsole(page)
  await page.goto('/console/devices/approve?handle=pending-device-1')
  await page.getByRole('button', { name: 'Approve', exact: true }).click()
  await expect(page.getByRole('button', { name: 'Revoke this key' })).toBeVisible()
  // A reload is the ordinary list: the offer belonged to the moment of approval.
  await page.reload()
  await expect(page.locator('section[aria-labelledby="h-device-keys"]')).toContainText('Studio Mac')
  await expect(page.getByRole('button', { name: 'Revoke this key' })).toHaveCount(0)
  await expect(page.getByText(/Approved as device key/)).toHaveCount(0)
  // The approved key is never read from the address.
  await page.goto('/console/credentials?approvedKey=device-1')
  await expect(page.locator('section[aria-labelledby="h-device-keys"]')).toContainText('Studio Mac')
  await expect(page.getByRole('button', { name: 'Revoke this key' })).toHaveCount(0)
  await expect(page.getByText(/Approved as device key/)).toHaveCount(0)
})

test('an account that asks for a code is shown it once, and can call the login off', async ({ page }) => {
  const state = await mockConsole(page)
  await page.route('**/v1/console/device/pending/pending-device-1', (route) =>
    route.fulfill({ json: { pending: { ...pendingDevice, confirmation_required: true } } }))
  await page.route('**/v1/console/device/pending/*/approve', (route) =>
    route.fulfill({ json: { confirmation_code: 'K7Q2-M9XD', expires_at: '2027-01-01T00:00:00Z' } }))
  await page.goto('/console/devices/approve?handle=pending-device-1')
  await expect(page.getByText(/Your account asks for a confirmation code/)).toBeVisible()
  await page.getByRole('button', { name: 'Approve', exact: true }).click()

  await expect(page.getByRole('heading', { name: 'Type this code into the terminal' })).toBeVisible()
  await expect(page.getByTestId('confirmation-code')).toHaveText('K7Q2-M9XD')
  await expect(page.getByText(/do not read it out or send it to anyone/)).toBeVisible()
  await page.getByRole('button', { name: 'Cancel this login' }).click()
  await expect(page.getByText('Login cancelled.', { exact: true })).toBeVisible()
  await expect(page.getByTestId('confirmation-code')).toHaveCount(0)
  expect(state.calls).toContain('POST /device/pending/pending-device-1/reject')
})

test('after a reload the approver sees the login waiting for its code, without the code', async ({ page }) => {
  await mockConsole(page)
  await page.route('**/v1/console/device/pending/pending-device-1', (route) =>
    route.fulfill({ json: { pending: { ...pendingDevice, status: 'awaiting_confirmation' } } }))
  await page.goto('/console/devices/approve?handle=pending-device-1')
  await expect(page.getByText(/You approved this login/)).toBeVisible()
  await expect(page.getByRole('button', { name: 'Approve', exact: true })).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Cancel this login' })).toBeVisible()
})

test('the device keys point to the confirmation-code setting, which is a personal setting', async ({ page }) => {
  const state = await mockConsole(page)
  await page.goto('/console/credentials')
  const deviceSection = page.locator('section[aria-labelledby="h-device-keys"]')
  await expect(deviceSection.getByText(/API keys are not affected/)).toBeVisible()
  await deviceSection.getByRole('link', { name: 'Sign-in security' }).click()
  await expect(page).toHaveURL(/\/console\/settings\/personal\/security$/)
  const toggle = page.getByRole('checkbox', { name: 'Ask for a confirmation code when approving a sign-in' })
  await expect(toggle).toBeDisabled()
  await page.getByRole('button', { name: 'Customize this setting' }).click()
  await toggle.check()
  await page.getByRole('button', { name: 'Save changes' }).click()
  await expect(page.getByText('Settings saved.', { exact: true })).toBeVisible()
  expect(state.bodies.get('PUT /settings')).toEqual({ values: { 'identity.deviceLoginConfirmation': 'true' } })
})

test('each device key says when and from where it was added', async ({ page }) => {
  await mockConsole(page)
  await page.goto('/console/credentials')
  await expect(page.locator('section[aria-labelledby="h-device-keys"]')).toContainText('Registered from 192.0.2.12')
})

test('an SSO sign-in started on the approval page asks to come back to it', async ({ page }) => {
  // AUTH-028: the sign-in page is drawn in place of the approval page, so the
  // provider link carries that page; the server keeps it in its sealed cookie.
  await mockConsole(page, { signedIn: false })
  await page.goto('/console/devices/approve?handle=pending-device-1')
  const sso = page.getByRole('link', { name: 'Sign in with Work SSO' })
  const href = new URL(String(await sso.getAttribute('href')), page.url())
  expect(href.pathname).toBe('/v1/console/auth/oidc/start')
  expect(href.searchParams.get('provider')).toBe('work')
  expect(href.searchParams.get('return')).toBe('/devices/approve?handle=pending-device-1')
})

test('a first SSO sign-in goes on to the page it started from once the account is made', async ({ page }) => {
  const state = await mockConsole(page, { signedIn: false })
  await page.route('**/v1/console/auth/oidc/create', (route) => {
    state.signedIn = true
    return route.fulfill({ json: { status: 'created', principal: { id: 'person-1' }, return_to: '/devices/approve?handle=pending-device-1' } })
  })
  await page.goto('/console/link')
  await page.getByRole('button', { name: 'Create an account', exact: true }).click()
  await expect(page).toHaveURL(/\/console\/devices\/approve\?handle=pending-device-1$/)
})

test('a password sign-in the server cannot check says to try later, not that the password is wrong', async ({ page }) => {
  await mockConsole(page, { signedIn: false })
  await page.route('**/v1/console/auth/login', (route) =>
    route.fulfill({ status: 503, json: { error: 'unavailable', code: 503, message: 'the server cannot reach a service it needs; try again shortly' } }))
  await page.goto('/console/overview')
  await page.locator('input[autocomplete="username"]').fill('morgan')
  await page.locator('input[autocomplete="current-password"]').fill('test-password')
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  await expect(page.getByText('The server cannot check sign-ins right now. Try again in a moment.')).toBeVisible()
})

test('once the code is typed at the machine, My credentials offers to revoke the key it became', async ({ page }) => {
  await mockConsole(page)
  let approved = false
  await page.route('**/v1/console/device/pending/pending-device-1', (route) => approved
    ? route.fulfill({ status: 404, json: { error: 'not_found', code: 404, message: 'no registration is waiting under this link' } })
    : route.fulfill({ json: { pending: { ...pendingDevice, confirmation_required: true } } }))
  await page.route('**/v1/console/device/pending/*/approve', (route) => {
    approved = true
    return route.fulfill({ json: { confirmation_code: 'K7Q2-M9XD', expires_at: '2027-01-01T00:00:00Z' } })
  })
  await page.goto('/console/devices/approve?handle=pending-device-1')
  await page.getByRole('button', { name: 'Approve', exact: true }).click()
  await expect(page.getByTestId('confirmation-code')).toHaveText('K7Q2-M9XD')
  // The fixture's device key carries the pending registration's fingerprint.
  await expect(page.getByRole('button', { name: 'Revoke this key' })).toBeVisible({ timeout: 8000 })
  await expect(page).toHaveURL(/\/console\/credentials$/)
  await expect(page.getByTestId('confirmation-code')).toHaveCount(0)
})

test('the device-key list does not depend on the settings', async ({ page }) => {
  const state = await mockConsole(page)
  state.failures.set('/settings', 503)
  await page.goto('/console/credentials')
  await expect(page.locator('section[aria-labelledby="h-device-keys"]')).toContainText('Studio Mac')
})
