import { test, expect, type Page } from '@playwright/test'
import { adminPermissions, mockConsole, noPageOverflow, seedAppearance } from './fixtures'

const configured = {
  id: 'corp', display_name: 'Corporate SSO', issuer: 'https://idp.example.test', client_id: 'qalum',
  has_secret: true, source: 'config', editable: false, enabled: true, active: true,
  scopes: [], insecure_skip_verify: false, groups_claim: '', allowed_groups: [], admin_groups: [], registration: '',
}
const stored = {
  id: 'team', display_name: 'Team IdP', issuer: 'https://team.example.test', client_id: 'team-client',
  has_secret: true, source: 'ui', editable: true, enabled: true, active: true,
  scopes: ['groups'], insecure_skip_verify: false, groups_claim: '', allowed_groups: [], admin_groups: [], registration: '',
}

// The settings endpoints are stubbed on top of the shared console mock; the
// server's rules (read-only config providers, lockout) are covered in Go.
async function mockProviders(page: Page, providers: unknown[]) {
  const sent: { method: string; path: string; body: unknown }[] = []
  await page.route('**/v1/console/admin/oidc/providers**', async (route) => {
    const request = route.request()
    const path = new URL(request.url()).pathname.replace('/v1/console', '')
    const method = request.method()
    if (method === 'GET') {
      return route.fulfill({ json: { providers, local_accounts: true, redirect_url: 'https://control.example.test/v1/console/auth/oidc/callback', default_registration: 'approval' } })
    }
    const body = request.postData() ? JSON.parse(request.postData() as string) : null
    sent.push({ method, path, body })
    if (method === 'DELETE') return route.fulfill({ json: { deleted: 'team' } })
    return route.fulfill({ status: method === 'POST' ? 201 : 200, json: { provider: stored } })
  })
  return sent
}

test('shows each provider with its source and whether it is in use', async ({ page }) => {
  await seedAppearance(page)
  await mockConsole(page, { permissions: [...adminPermissions, 'settings:write'] })
  await mockProviders(page, [configured, stored, { ...stored, id: 'old', display_name: 'Old', enabled: false, active: false, inactive_reason: 'disabled' }])
  await page.goto('/console/oidc')

  // A page of the system settings now (DESIGN.qalum-settings.md).
  await expect(page).toHaveURL(/\/console\/settings\/system\/oidc$/)
  await expect(page.getByRole('heading', { name: 'OIDC providers', level: 2 })).toBeVisible()
  await expect(page.getByText('https://control.example.test/v1/console/auth/oidc/callback')).toBeVisible()
  await expect(page.getByText('2 offered at sign-in')).toBeVisible()

  const corp = page.getByRole('row', { name: /Corporate SSO/ })
  await expect(corp.getByText('Configuration', { exact: true })).toBeVisible()
  await expect(corp.getByText('In use', { exact: true })).toBeVisible()
  // A configured provider offers no way to change it.
  await expect(corp.getByRole('button')).toHaveCount(0)

  const team = page.getByRole('row', { name: /Team IdP/ })
  await expect(team.getByText('Console', { exact: true })).toBeVisible()
  await expect(team.getByRole('button', { name: 'Edit' })).toBeVisible()
  await expect(page.getByRole('row', { name: /Old/ }).getByText('Disabled', { exact: true })).toBeVisible()
  await noPageOverflow(page)
})

test('the redirect URL sits below the list with a copy button', async ({ page, context }) => {
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  await seedAppearance(page)
  await mockConsole(page, { permissions: [...adminPermissions, 'settings:write'] })
  await mockProviders(page, [configured])
  await page.goto('/console/oidc')

  const url = 'https://control.example.test/v1/console/auth/oidc/callback'
  const table = await page.getByRole('table').boundingBox()
  const code = await page.getByText(url).boundingBox()
  expect(code!.y).toBeGreaterThan(table!.y + table!.height)

  await page.getByRole('button', { name: 'Copy URL' }).click()
  await expect(page.getByRole('button', { name: 'Copied' })).toBeVisible()
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(url)
})

test('adds a provider and sends the secret only in the request', async ({ page }) => {
  await seedAppearance(page)
  await mockConsole(page, { permissions: [...adminPermissions, 'settings:write'] })
  const sent = await mockProviders(page, [configured])
  await page.goto('/console/oidc')

  await page.getByRole('button', { name: 'Add provider' }).click()
  await page.getByLabel('Provider Name', { exact: true }).fill('team')
  await page.getByLabel('Issuer URL').fill('https://team.example.test')
  await page.getByLabel('Client ID').fill('team-client')
  await page.getByLabel('Client secret').fill('s3cret')
  await page.getByRole('button', { name: 'Save' }).click()

  await expect(page.getByText('Provider team added.')).toBeVisible()
  expect(sent).toHaveLength(1)
  expect(sent[0]).toMatchObject({ method: 'POST', body: { id: 'team', issuer: 'https://team.example.test', client_secret: 's3cret', enabled: true } })
})

test('a provider that skips certificate verification is flagged and sends the choice', async ({ page }) => {
  await seedAppearance(page)
  await mockConsole(page, { permissions: [...adminPermissions, 'settings:write'] })
  const sent = await mockProviders(page, [{ ...stored, insecure_skip_verify: true }])
  await page.goto('/console/oidc')

  const team = page.getByRole('row', { name: /Team IdP/ })
  await expect(team.getByText('Certificate not verified')).toBeVisible()

  await team.getByRole('button', { name: 'Edit' }).click()
  await expect(page.getByLabel('Skip certificate verification')).toBeChecked()
  await expect(page.getByLabel('CA certificate')).toBeDisabled()
  await expect(page.getByLabel('Scopes')).toHaveValue('groups')
  await page.getByLabel('Skip certificate verification').uncheck()
  await page.getByLabel('CA certificate').fill('-----BEGIN CERTIFICATE-----')
  await page.getByRole('button', { name: 'Save' }).click()

  await expect(page.getByText('Provider team saved.')).toBeVisible()
  expect(sent[0].body).toMatchObject({ insecure_skip_verify: false, ca_pem: '-----BEGIN CERTIFICATE-----', scopes: 'groups' })
})

test('optional settings are folded away, and scopes and groups are sent as typed', async ({ page }) => {
  await seedAppearance(page)
  await mockConsole(page, { permissions: [...adminPermissions, 'settings:write'] })
  const sent = await mockProviders(page, [])
  await page.goto('/console/oidc')

  await page.getByRole('button', { name: 'Add provider' }).click()
  await expect(page.getByLabel('Scopes')).toBeHidden()
  await expect(page.getByLabel('CA certificate')).toBeHidden()

  await page.getByLabel('Provider Name', { exact: true }).fill('kc')
  await page.getByLabel('Issuer URL').fill('https://kc.example.test')
  await page.getByLabel('Client ID').fill('qalum')
  await page.getByText('Scopes and groups').click()
  await expect(page.getByLabel('Scopes')).toHaveValue('openid profile email')
  await page.getByLabel('Scopes').fill('openid profile urn:custom:groups')
  await page.getByLabel('Groups claim').fill('realm_access.roles')
  await page.getByLabel('Allowed groups').fill('staff\nDomain Admins\n')
  await page.getByLabel('Admin groups').fill('Domain Admins')
  await page.getByRole('button', { name: 'Save' }).click()

  await expect(page.getByText('Provider kc added.')).toBeVisible()
  expect(sent[0].body).toMatchObject({
    scopes: 'openid profile urn:custom:groups', groups_claim: 'realm_access.roles',
    allowed_groups: ['staff', 'Domain Admins'], admin_groups: ['Domain Admins'],
  })
})

test('editing keeps the issuer fixed and an empty secret out of the request', async ({ page }) => {
  await seedAppearance(page)
  await mockConsole(page, { permissions: [...adminPermissions, 'settings:write'] })
  const sent = await mockProviders(page, [configured, stored])
  await page.goto('/console/oidc')

  await page.getByRole('row', { name: /Team IdP/ }).getByRole('button', { name: 'Edit' }).click()
  await expect(page.getByLabel('Issuer URL')).toBeDisabled()
  await expect(page.getByLabel('Provider Name', { exact: true })).toBeDisabled()
  await page.getByLabel('Client ID').fill('renamed')
  await page.getByRole('button', { name: 'Save' }).click()

  await expect(page.getByText('Provider team saved.')).toBeVisible()
  expect(sent[0].method).toBe('PUT')
  expect(sent[0].path).toBe('/admin/oidc/providers/team')
  expect(sent[0].body).not.toHaveProperty('client_secret')
  expect(sent[0].body).toMatchObject({ client_id: 'renamed' })
})

test('a provider says what new accounts become, and the list shows what it inherits', async ({ page }) => {
  await seedAppearance(page)
  await mockConsole(page, { permissions: [...adminPermissions, 'settings:write'] })
  const sent = await mockProviders(page, [
    { ...configured, registration: 'auto' },
    { ...stored, registration: '' },
  ])
  await page.goto('/console/oidc')

  // A configured provider's own word is shown but cannot be changed here; one
  // that sets nothing is labelled with the server default it falls back to.
  await expect(page.getByRole('row', { name: /Corporate SSO/ }).getByText('New accounts: Auto-approve')).toBeVisible()
  const team = page.getByRole('row', { name: /Team IdP/ })
  await expect(team.getByText('New accounts: Needs approval (default)')).toBeVisible()

  await team.getByRole('button', { name: 'Edit' }).click()
  const select = page.getByLabel('New accounts', { exact: true })
  await expect(select).toHaveValue('')
  await expect(select.locator('option').first()).toHaveText('Use the server default (Needs approval)')
  await select.selectOption('auto')
  await page.getByRole('button', { name: 'Save' }).click()

  await expect(page.getByText('Provider team saved.')).toBeVisible()
  expect(sent[0].body).toMatchObject({ registration: 'auto' })
})

test('a new provider sends an empty registration unless one is chosen', async ({ page }) => {
  await seedAppearance(page)
  await mockConsole(page, { permissions: [...adminPermissions, 'settings:write'] })
  const sent = await mockProviders(page, [])
  await page.goto('/console/oidc')

  await page.getByRole('button', { name: 'Add provider' }).click()
  await page.getByLabel('Provider Name', { exact: true }).fill('kc')
  await page.getByLabel('Issuer URL').fill('https://kc.example.test')
  await page.getByLabel('Client ID').fill('qalum')
  await page.getByRole('button', { name: 'Save' }).click()

  await expect(page.getByText('Provider kc added.')).toBeVisible()
  expect(sent[0].body).toMatchObject({ registration: '' })
})

test('deleting asks first', async ({ page }) => {
  await seedAppearance(page)
  await mockConsole(page, { permissions: [...adminPermissions, 'settings:write'] })
  const sent = await mockProviders(page, [stored])
  await page.goto('/console/oidc')

  await page.getByRole('button', { name: 'Delete' }).click()
  await expect(page.getByRole('dialog')).toContainText('Delete provider team?')
  expect(sent).toHaveLength(0)
  await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click()
  await expect(page.getByText('Provider team deleted.')).toBeVisible()
  expect(sent).toEqual([{ method: 'DELETE', path: '/admin/oidc/providers/team', body: null }])
})

test('the page needs settings:write', async ({ page }) => {
  await seedAppearance(page)
  await mockConsole(page, { permissions: adminPermissions })
  await page.goto('/console/oidc')
  // Without settings:write there is no system settings scope: the personal
  // settings are shown, and nothing names the providers.
  await expect(page.getByRole('tab', { name: 'System settings' })).toHaveCount(0)
  await expect(page.getByRole('link', { name: 'OIDC providers' })).toHaveCount(0)
})
