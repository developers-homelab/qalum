import { test, expect } from '@playwright/test'
import AxeBuilder from '@axe-core/playwright'
import { capture, connections, freezeVisualTime, mockConsole, noPageOverflow, remoteAdminPermissions, seedAppearance } from './fixtures'

test('live connections filter by source, sort numerically, and name the device before closing', async ({ page }) => {
  await seedAppearance(page)
  await mockConsole(page)
  await page.goto('/console/mine')
  await expect(page.locator('.connection-table tbody tr')).toHaveCount(4)
  await page.locator('.nav-fold').click()
  await expect(page.locator('nav').getByRole('link', { name: 'My tunnels', exact: true })).toHaveAttribute('aria-current', 'page')
  await page.locator('.nav-fold').click()
  await page.getByRole('searchbox', { name: 'Search URL, device or IP' }).fill('Build runner')
  await expect(page.locator('.connection-table tbody tr')).toHaveCount(1)
  await expect(page.locator('.connection-table tbody')).toContainText('preview.qalum.example.test')
  await page.getByRole('searchbox').fill('no-such-device')
  await expect(page.getByText('No matching tunnels')).toBeVisible()
  await page.getByRole('button', { name: 'Reset filters' }).click()
  await page.getByRole('button', { name: 'Requests', exact: true }).click()
  await expect(page.locator('.connection-table tbody tr').first()).toContainText(connections.at(-1)!.public_host)
  await page.locator('.connection-table tbody tr').first().getByRole('button', { name: 'Close', exact: true }).click()
  await expect(page.locator('.confirm-context')).toContainText('Laptop')
  await page.getByRole('dialog').getByRole('button', { name: 'Cancel', exact: true }).click()
  await expect(page.locator('.connection-table tbody tr')).toHaveCount(4)
})

test('dawn and dusk use distinct terrain and preview closes back to the saved appearance', async ({ page }) => {
  await seedAppearance(page, 'day')
  await mockConsole(page)
  await page.goto('/console/mine')
  await expect(page.locator('.habitat')).toBeVisible()
  await expect(page.locator('details.appearance-preview')).not.toBeVisible()
  await page.getByTestId('appearance-trigger').click()
  await page.locator('.appearance-preview summary').click()
  const slider = page.getByRole('slider', { name: 'Preview time' })
  await slider.fill('360')
  const dawn = await page.locator('html').evaluate(el => getComputedStyle(el).getPropertyValue('--scene-clay'))
  await slider.fill('1080')
  const dusk = await page.locator('html').evaluate(el => getComputedStyle(el).getPropertyValue('--scene-clay'))
  expect(dusk).not.toBe(dawn)
  await page.getByTestId('appearance-dialog').getByRole('button', { name: 'Done', exact: true }).click()
  await expect(page.locator('html')).toHaveAttribute('data-daylight', 'day')
  await expect(slider).not.toBeVisible()
})

for (const width of [1440, 390]) test('approved layout remains readable at ' + width, async ({ page }, testInfo) => {
  await page.setViewportSize({ width, height: 900 })
  await freezeVisualTime(page)
  await seedAppearance(page, width === 390 ? 'night' : 'day', false, 'zh-TW')
  await mockConsole(page, { permissions: remoteAdminPermissions })
  for (const view of ['mine','access/users','remote','credentials','sessions','admin/remote']) {
    await page.goto('/console/' + view)
    await expect(page.locator('h1')).toBeVisible()
    await noPageOverflow(page)
    await capture(page, testInfo, view.replaceAll('/','-') + '-' + width)
  }
  const audit = await new AxeBuilder({ page }).withTags(['wcag2a','wcag2aa','wcag21aa','wcag22aa']).analyze()
  expect(audit.violations).toEqual([])
})

