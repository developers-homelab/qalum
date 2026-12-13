import AxeBuilder from '@axe-core/playwright'
import { expect, test, type Page } from '@playwright/test'
import { adminPermissions, mockConsole, noPageOverflow, seedAppearance, userPermissions } from './fixtures'
import { settingsEn, settingsJa, settingsZhTW } from '../src/locales/settings'

// settings.spec.ts covers the settings pages (DESIGN.qalum-settings.md):
// every account has its personal settings, each system page appears to
// whoever holds its permission, a value says where it comes from, and a page's
// changes are saved together.

const settingsAdmin = [...adminPermissions, 'settings:write']

async function axe(page: Page) {
  const result = await new AxeBuilder({ page }).include('main').withTags(['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa']).analyze()
  expect(result.violations, JSON.stringify(result.violations, null, 2)).toEqual([])
}

test.beforeEach(async ({ page }) => { await seedAppearance(page) })

test('an ordinary account reaches its personal settings from the manage group', async ({ page }) => {
  await mockConsole(page, { permissions: userPermissions })
  await page.goto('/console/mine')
  const nav = page.locator('nav')
  await expect(nav.getByRole('heading', { name: 'Administration' })).toBeVisible()
  await nav.getByRole('link', { name: 'Settings', exact: true }).click()
  await expect(page).toHaveURL(/\/console\/settings\/personal\/security$/)
  await expect(page.getByRole('tab', { name: 'Personal settings' })).toHaveAttribute('aria-selected', 'true')
  await expect(page.getByRole('tab', { name: 'System settings' })).toHaveCount(0)
  // A system page's address shows the personal settings instead.
  await page.goto('/console/settings/system/console')
  await expect(page.getByRole('heading', { name: 'Sign-in security', level: 2 })).toBeVisible()
  await axe(page)
})

test('a value says where it comes from, and a page\'s changes are saved together', async ({ page }) => {
  const state = await mockConsole(page, { permissions: settingsAdmin })
  await page.goto('/console/settings/system/console')
  await expect(page.getByRole('heading', { name: 'General and console', level: 2 })).toBeVisible()
  const poll = page.getByLabel('Live data update interval')
  await expect(poll).toHaveValue('5s')
  await expect(poll).toBeDisabled()
  await expect(page.getByText('Built-in default').first()).toBeVisible()
  // The console's own switch is the deployment's: shown, not changeable.
  await expect(page.getByLabel('Console enabled')).toBeDisabled()

  const row = page.locator('.setting', { has: poll })
  await row.getByRole('button', { name: 'Customize this setting' }).click()
  await poll.fill('10s')
  await expect(page.getByText('1 unsaved changes')).toBeVisible()
  await page.getByRole('button', { name: 'Save changes' }).click()
  await expect(page.getByText('Settings saved.', { exact: true })).toBeVisible()
  expect(state.bodies.get('PUT /settings')).toEqual({ values: { 'console.pollInterval': '10s' } })
  await expect(row.getByText('Global DB')).toBeVisible()

  // Inherit again sends null: the global value goes and the default decides.
  await row.getByRole('button', { name: 'Inherit again' }).click()
  await page.getByRole('button', { name: 'Save changes' }).click()
  expect(state.bodies.get('PUT /settings')).toEqual({ values: { 'console.pollInterval': null } })
  await expect(poll).toHaveValue('5s')
  await axe(page)
})

test('the source of a value can be unfolded, provider by provider', async ({ page }) => {
  await mockConsole(page, { permissions: settingsAdmin })
  await page.goto('/console/settings/system/tunnels')
  const row = page.locator('.setting', { has: page.getByLabel('Control host') })
  await row.getByRole('button', { name: 'Source' }).click()
  await expect(row.locator('.chain')).toContainText('control.host')
  await expect(row.locator('.chain')).toContainText('Deployment config')
  await expect(row.locator('.chain')).toContainText('in use')
  await expect(row).toContainText('configuration file')
})

test('leaving a page with unsaved changes asks first', async ({ page }) => {
  await mockConsole(page, { permissions: settingsAdmin })
  await page.goto('/console/settings/system/console')
  const row = page.locator('.setting', { has: page.getByLabel('Live data update interval') })
  await row.getByRole('button', { name: 'Customize this setting' }).click()
  await page.getByLabel('Live data update interval').fill('7s')
  await page.getByRole('link', { name: /Limits and timeouts/ }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog).toContainText('This page has unsaved changes.')
  await dialog.getByRole('button', { name: 'Cancel' }).click()
  await expect(page).toHaveURL(/\/settings\/system\/console$/)
  await page.getByRole('link', { name: /Limits and timeouts/ }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Discard and leave' }).click()
  await expect(page).toHaveURL(/\/settings\/system\/limits$/)
})

test('a tunnel domain is added and removed; the deployment\'s own cannot be', async ({ page }) => {
  const state = await mockConsole(page, { permissions: settingsAdmin })
  await page.goto('/console/settings/system/tunnels')
  const domains = page.locator('section[aria-labelledby="h-domains"]')
  const configured = domains.getByRole('row', { name: /tunnel\.example\.test/ })
  await expect(configured).toContainText('Deployment config')
  await expect(configured.getByRole('button', { name: 'Remove' })).toHaveCount(0)
  await expect(domains).toContainText('wildcard DNS record')

  await domains.getByLabel('ID').fill('extra')
  await domains.getByLabel('Host').fill('extra.example.test')
  await domains.getByRole('button', { name: 'Add domain' }).click()
  await expect(page.getByText('Domain extra.example.test added.')).toBeVisible()
  expect(state.bodies.get('PUT /settings')).toEqual({ values: { 'domains.1.id': 'extra', 'domains.1.host': 'extra.example.test' } })

  const added = domains.getByRole('row', { name: /extra\.example\.test/ })
  await expect(added).toContainText('Global DB')
  await added.getByRole('button', { name: 'Remove' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Remove' }).click()
  await expect(page.getByText('Domain extra.example.test removed.')).toBeVisible()
  await expect(added).toHaveCount(0)
})

test('the deployment page is read-only and never shows a secret', async ({ page }) => {
  await mockConsole(page, { permissions: settingsAdmin })
  await page.goto('/console/settings/system/deployment')
  await expect(page.getByText(/The deployment manages these settings/)).toBeVisible()
  await expect(page.locator('.setting', { hasText: 'Database URL' })).toContainText('Not set')
  await expect(page.getByRole('button', { name: 'Save changes' })).toHaveCount(0)
})

test('the sources page lists every setting with where it comes from', async ({ page }) => {
  await mockConsole(page, { permissions: settingsAdmin })
  await page.goto('/console/settings/system/sources')
  const table = page.locator('table')
  await expect(table.getByRole('row', { name: /Live data update interval/ })).toContainText('Built-in default')
  await expect(table.getByRole('row', { name: /Control host/ })).toContainText('Deployment config')
  // SET-009: a deployment value says which part of the deployment set it.
  await expect(table.getByRole('row', { name: /Control host/ })).toContainText('configuration file')
  await page.getByLabel('Page', { exact: true }).selectOption('deployment')
  await expect(table.getByRole('row', { name: /Live data update interval/ })).toHaveCount(0)
})

test('a long sources list is grouped by page, narrowed by search, and keeps its headings in view', async ({ page }) => {
  await mockConsole(page, { permissions: settingsAdmin })
  // As many settings as a server has, a few of them changed from the default.
  const groups = ['deployment', 'console', 'limits', 'identity', 'audit', 'tunnels']
  const settings = Array.from({ length: 42 }, (_, i) => {
    const group = groups[i % groups.length]
    const changed = i % 7 === 0
    const value = changed ? `custom-${i}` : `default-${i}`
    return {
      name: `${group}.sample${i}`, group, kind: 'string', apply: 'restart', providers: ['global', 'config', 'default'],
      value, has_value: true, provider: changed ? 'global' : 'default', secret: false, locked: false, writable: false,
      chain: [
        { provider: 'global', value: changed ? value : '', has: changed },
        { provider: 'config', value: '', has: false },
        { provider: 'default', value: `default-${i}`, has: true },
      ],
    }
  })
  await page.route('**/v1/console/settings?scope=global', (route) => route.request().method() === 'GET'
    ? route.fulfill({ json: { scope: 'global', settings, lists: [], next_index: {} } })
    : route.fallback())
  await page.goto('/console/settings/system/sources')
  const table = page.getByRole('table', { name: 'Setting sources' })
  await expect(page.getByText('42 of 42', { exact: true })).toBeVisible()

  // Grouped in the order of the pages, not by the keys' alphabet.
  const heads = await table.locator('th[scope="rowgroup"]').allInnerTexts()
  expect(heads.map((h) => h.replace(/\s*\d+\s*$/, '').trim())).toEqual([
    'General and console', 'Sign-in and registration', 'Domains and tunnels', 'Limits and timeouts', 'Audit policy', 'Deployment and storage',
  ])

  // The list scrolls inside its region, and the column headings stay at its top.
  // The page's section has the same name; the table's region is the scroller.
  const region = page.locator('.table-scroll', { has: table })
  expect(await region.evaluate((el) => el.scrollHeight > el.clientHeight)).toBeTruthy()
  await region.evaluate((el) => { el.scrollTop = el.scrollHeight })
  const [regionTop, headTop] = await Promise.all([
    region.evaluate((el) => el.getBoundingClientRect().top),
    table.locator('thead th').first().evaluate((el) => el.getBoundingClientRect().top),
  ])
  expect(Math.abs(headTop - regionTop)).toBeLessThan(2)

  // A group closes; a search opens every group again and matches values too.
  await table.getByRole('button', { name: /^General and console/ }).click()
  await expect(table.getByRole('row', { name: /console\.sample1\b/ })).toHaveCount(0)
  await page.getByRole('searchbox', { name: 'Search settings or values…' }).fill('custom-7')
  await expect(page.getByText('1 of 42', { exact: true })).toBeVisible()
  await expect(table).toContainText('console.sample7')
  await page.getByRole('searchbox', { name: 'Search settings or values…' }).fill('')

  // Only what is not the built-in default.
  await page.getByLabel('Only values not from the built-in default').check()
  await expect(page.getByText('6 of 42', { exact: true })).toBeVisible()
  await expect(table).not.toContainText('Built-in default')
  await page.getByRole('searchbox', { name: 'Search settings or values…' }).fill('nothing-matches')
  await expect(page.getByText('No setting matches.', { exact: true })).toBeVisible()
  await axe(page)
})

const tables = { en: settingsEn, 'zh-TW': settingsZhTW, ja: settingsJa } as const
for (const locale of ['zh-TW', 'ja'] as const) {
  test(`the settings render in ${locale} at 390px without missing keys or overflow`, async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 })
    await seedAppearance(page, 'day', false, locale)
    await mockConsole(page, { permissions: [...settingsAdmin, 'remote:enable'] })
    for (const route of ['personal/security', 'personal/my-remote', 'system/console', 'system/tunnels', 'system/sources']) {
      await page.goto(`/console/settings/${route}`)
      await expect(page.getByRole('heading', { level: 1 })).toHaveText(tables[locale].settingsTitle)
      const main = page.locator('main')
      expect(await main.innerText()).not.toMatch(/\b(settings|domains|sources|myRemote)[A-Z][A-Za-z_]+\b/)
      await noPageOverflow(page)
      await axe(page)
    }
  })
}
