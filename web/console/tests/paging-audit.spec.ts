import { test, expect } from '@playwright/test'
import AxeBuilder from '@axe-core/playwright'
import { auditEvents, connections, mockConsole, noPageOverflow, seedAppearance, userPermissions } from './fixtures'

// paging-audit.spec.ts covers 0.6.0 in the console: every list pages through
// the shared "load more" (CN-042), counts come from the server's total rather
// than a page's length (CN-044), and the audit page (CN-084).

test('the audit page reads the trail newest first and names who acted', async ({ page }) => {
  await seedAppearance(page)
  await mockConsole(page)
  await page.goto('/console/audit')
  await expect(page.getByRole('heading', { name: 'Audit trail', level: 1 })).toBeVisible()
  const rows = page.locator('tbody tr')
  await expect(rows).toHaveCount(2)
  await expect(rows.first()).toContainText('principal_suspended')
  await expect(rows.first()).toContainText('Alex Rivera')
  await expect(rows.first()).toContainText('Morgan Chen')
  await expect(rows.first()).toContainText('reason=left the team')
  await expect(rows.nth(1)).toContainText('console_login')
  const result = await new AxeBuilder({ page }).include('main').withTags(['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa']).analyze()
  expect(result.violations, JSON.stringify(result.violations, null, 2)).toEqual([])
})

test('audit filters are sent as the export filters, as instants', async ({ page }) => {
  await seedAppearance(page)
  const state = await mockConsole(page)
  await page.goto('/console/audit')
  await expect(page.locator('tbody tr')).toHaveCount(2)
  await page.getByLabel('From', { exact: true }).fill('2026-09-10T09:00')
  await page.getByLabel('To', { exact: true }).fill('2026-09-10T10:30')
  await page.getByLabel('Account ID', { exact: true }).fill('person-2')
  await page.getByLabel('Event type', { exact: true }).fill('console_login')
  await page.getByRole('button', { name: 'Apply', exact: true }).click()
  // The browser runs in Asia/Taipei: 09:00 there is 01:00 UTC.
  await expect.poll(() => state.calls.find((call) => call.startsWith('GET /admin/audit/events?'))).toBeTruthy()
  const call = state.calls.filter((c) => c.startsWith('GET /admin/audit/events?')).at(-1) ?? ''
  const query = new URLSearchParams(call.split('?')[1])
  expect(query.get('since')).toBe('2026-09-10T01:00:00.000Z')
  expect(query.get('until')).toBe('2026-09-10T02:30:00.000Z')
  expect(query.get('principal')).toBe('person-2')
  expect(query.get('type')).toBe('console_login')
})

test('audit export follows the cursor and downloads every page as JSON Lines', async ({ page }) => {
  await seedAppearance(page)
  await mockConsole(page)
  const exportCalls: string[] = []
  await page.route('**/v1/console/admin/audit/export*', async (route) => {
    const url = new URL(route.request().url())
    exportCalls.push(url.search)
    if (!url.searchParams.has('cursor')) {
      await route.fulfill({ status: 200, contentType: 'application/x-ndjson', headers: { 'X-Qalum-Next-Cursor': 'p2', 'X-Qalum-Truncated': 'true' }, body: JSON.stringify(auditEvents[1]) + '\n' })
    } else {
      await route.fulfill({ status: 200, contentType: 'application/x-ndjson', body: JSON.stringify(auditEvents[0]) + '\n' })
    }
  })
  await page.goto('/console/audit')
  const download = page.waitForEvent('download')
  await page.getByRole('button', { name: 'Export JSON Lines', exact: true }).click()
  const file = await download
  const text = await (await file.createReadStream()).toArray().then((chunks) => Buffer.concat(chunks).toString('utf8'))
  expect(text.trim().split('\n').map((line) => JSON.parse(line).id)).toEqual(['evt_login', 'evt_suspend'])
  expect(exportCalls).toEqual(['', '?cursor=p2'])
  await expect(page.getByText('Exported 2 records.')).toBeVisible()
})

test('the audit page is not offered without audit:read', async ({ page }) => {
  await seedAppearance(page)
  await mockConsole(page, { permissions: userPermissions })
  await page.goto('/console/audit')
  await expect(page).toHaveURL(/\/console\/mine$/)
  await expect(page.getByRole('link', { name: 'Audit trail' })).toHaveCount(0)
})

test('a live list pages, and a poll keeps the pages already shown', async ({ page }) => {
  await seedAppearance(page)
  await mockConsole(page)
  const calls: string[] = []
  await page.route('**/v1/console/admin/connections*', async (route) => {
    const url = new URL(route.request().url())
    calls.push(url.search)
    const second = url.searchParams.get('cursor') === 'p2'
    await route.fulfill({ json: {
      node: 'harbor-tpe-01', poll_interval_seconds: 60, total: connections.length,
      connections: second ? connections.slice(2) : connections.slice(0, 2), next_cursor: second ? '' : 'p2',
    } })
  })
  await page.goto('/console/connections')
  await expect(page.locator('tbody tr')).toHaveCount(2)
  await page.getByRole('button', { name: 'Load more', exact: true }).click()
  await expect(page.locator('tbody tr')).toHaveCount(4)
  await expect(page.locator('.more button')).toHaveCount(0)
  calls.length = 0
  await page.getByRole('button', { name: 'Refresh', exact: true }).click()
  // The refresh reads both pages again rather than falling back to the first.
  await expect.poll(() => calls).toEqual(['', '?cursor=p2'])
  await expect(page.locator('tbody tr')).toHaveCount(4)
  await noPageOverflow(page)
})

test('the overview counts from the server total, not from a page', async ({ page }) => {
  await seedAppearance(page)
  await mockConsole(page)
  await page.route('**/v1/console/admin/connections*', (route) => route.fulfill({ json: {
    node: 'harbor-tpe-01', poll_interval_seconds: 60, total: 137, connections: connections.slice(0, 2), next_cursor: 'p2',
  } }))
  await page.route('**/v1/console/admin/users/pending*', (route) => route.fulfill({ json: { pending: [], total: 64, next_cursor: 'later' } }))
  await page.goto('/console/overview')
  await expect(page.locator('.metric').filter({ hasText: '137' })).toHaveCount(1)
  await expect(page.locator('.metric').filter({ hasText: '64' })).toHaveCount(1)
})

test('my credentials page each list on its own', async ({ page }) => {
  await seedAppearance(page)
  const state = await mockConsole(page)
  await page.route('**/v1/console/me/devicekeys*', async (route) => {
    const url = new URL(route.request().url())
    const second = url.searchParams.get('cursor') === 'k2'
    await route.fulfill({ json: { device_keys: [{ id: second ? 'device-2' : 'device-1', kind: 'device', hostname: second ? 'second-box' : 'first-box', label: '', fingerprint: 'SHA256:x', registered_from: '', created_at: '2026-09-10T01:30:00Z', last_used_at: '', connected: false }], next_cursor: second ? '' : 'k2' } })
  })
  await page.goto('/console/credentials')
  await expect(page.getByText('first-box')).toBeVisible()
  await page.locator('section[aria-labelledby="h-device-keys"] .more button').click()
  await expect(page.getByText('second-box')).toBeVisible()
  await expect(page.locator('section[aria-labelledby="h-device-keys"] .more button')).toHaveCount(0)
  expect(state.calls.filter((c) => c.startsWith('GET /me/apikeys'))).toHaveLength(1)
})
