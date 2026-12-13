import { test, expect } from '@playwright/test'
import AxeBuilder from '@axe-core/playwright'
import { capture, chooseAppearance, connections, freezeVisualTime, mockConsole, noPageOverflow, seedAppearance } from './fixtures'

test('overview keeps independent summary timestamps and the three latest connections', async ({ page }) => {
  await page.clock.install({ time: new Date('2026-09-10T12:00:00+08:00') })
  const state = await mockConsole(page)
  await page.goto('/console/overview')
  await expect(page.locator('.overview-prefix')).toHaveText(['docs', 'api', 'preview'])
  await expect(page.locator('.metric strong')).toHaveText(['4', '1'])
  const previous = await page.locator('.metric-time').allTextContents()
  state.failures.set('/admin/users/pending', 503)
  await page.clock.fastForward(5000)
  await page.getByRole('button', { name: 'Refresh', exact: true }).click()
  await expect(page.getByRole('alert')).toContainText('Test service unavailable')
  await expect(page.getByText('Showing the last successful result.', { exact: false })).toBeVisible()
  await expect(page.locator('.metric strong')).toHaveText(['4', '1'])
  await expect(page.locator('.metric-time').nth(1)).toHaveText(previous[1])
  await expect(page.locator('.metric-time').first()).not.toHaveText(previous[0])
})

test('a failed burrow illustration still keeps the sky backdrop and login form usable', async ({ page }) => {
  await seedAppearance(page, 'day')
  await mockConsole(page, { signedIn: false })
  await page.route('**/burrow/*.webp', (route) => route.abort('failed'))
  await page.goto('/console/overview')
  await expect(page.locator('input[autocomplete="username"]')).toBeVisible()
  await expect(page.getByTestId('burrow-scene')).toBeVisible()
  await chooseAppearance(page, 'night')
  await expect(page.locator('html')).toHaveAttribute('data-daylight', 'night')
  await expect(page.locator('input[autocomplete="username"]')).toBeEnabled()
})

test('OIDC pending lookup distinguishes service failure from expired link', async ({ page }) => {
  const state = await mockConsole(page, { signedIn: false })
  state.failures.set('/auth/oidc/pending', 503)
  await page.goto('/console/link')
  await expect(page.getByRole('alert')).toContainText('Test service unavailable')
  await expect(page.getByRole('button', { name: 'Link to this account', exact: true })).toHaveCount(0)
  state.failures.delete('/auth/oidc/pending')
  await page.getByRole('button', { name: 'Retry', exact: true }).click()
  await expect(page.getByRole('button', { name: 'Link to this account', exact: true })).toBeVisible()
  state.failures.set('/auth/oidc/pending', 404)
  await page.reload()
  await expect(page.getByRole('alert')).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Link to this account', exact: true })).toHaveCount(0)
  await expect(page.locator('.link a')).toBeVisible()
})

test('clipboard denial keeps the one-time key available for manual copying', async ({ page }) => {
  await mockConsole(page)
  await page.addInitScript(() => {
    Object.defineProperty(navigator.clipboard, 'writeText', { value: () => Promise.reject(new Error('Denied')) })
  })
  await page.goto('/console/credentials?tab=api')
  await page.locator('form.newkey input').fill('Build runner')
  await page.locator('form.newkey').getByRole('button', { name: 'Create', exact: true }).click()
  await page.getByRole('button', { name: 'Copy API key', exact: true }).click()
  await expect(page.getByText('Copy was unavailable.', { exact: false })).toBeVisible()
  await expect(page.getByText('pt_test_ONCE_ONLY_secret_4xZ', { exact: true })).toBeVisible()
})

test('clipboard denial on a tunnel URL points to its link instead', async ({ page }) => {
  await mockConsole(page)
  await page.addInitScript(() => {
    Object.defineProperty(navigator.clipboard, 'writeText', { value: () => Promise.reject(new Error('Denied')) })
  })
  await page.goto('/console/connections')
  const host = connections[0].public_host
  const row = page.getByRole('row').filter({ hasText: host })
  await row.getByRole('button', { name: `Copy the URL of ${host}`, exact: true }).click()
  await expect(row.getByRole('status')).toHaveText('Copy was unavailable. Copy the link from its right-click menu instead.')
  await expect(row.getByRole('button', { name: 'Copied', exact: true })).toHaveCount(0)
  await expect(row.getByRole('link', { name: `${host} (opens in a new tab)`, exact: true })).toHaveAttribute('href', `https://${host}`)
})

test('keyboard can edit appearance, sign in, and cancel a destructive action', async ({ page }) => {
  await seedAppearance(page, 'day')
  const state = await mockConsole(page, { signedIn: false })
  await page.goto('/console/connections')
  const trigger = page.getByTestId('appearance-trigger')
  await trigger.focus()
  await page.keyboard.press('Enter')
  await expect(page.getByTestId('appearance-close')).toBeFocused()
  await page.getByTestId('appearance-fixed-trigger').click()
  await page.keyboard.press('ArrowDown')
  await page.keyboard.press('Enter')
  await expect(page.locator('html')).toHaveAttribute('data-daylight', 'dusk')
  for (let i = 0; i < 10; i++) {
    await page.keyboard.press('Tab')
    expect(await page.evaluate(() => !!document.activeElement?.closest('.appearance-dialog'))).toBeTruthy()
  }
  await page.keyboard.press('Escape')
  await expect(trigger).toBeFocused()
  await page.keyboard.press('Tab')
  await expect(page.locator('input[autocomplete="username"]')).toBeFocused()
  await page.keyboard.type('morgan')
  await page.keyboard.press('Tab')
  await expect(page.locator('input[autocomplete="current-password"]')).toBeFocused()
  await page.keyboard.type('test-password')
  await page.keyboard.press('Enter')
  const close = page.getByRole('button', { name: 'Close', exact: true }).first()
  await expect(close).toBeVisible()
  await close.focus()
  await page.keyboard.press('Enter')
  const cancel = page.getByRole('dialog').getByRole('button', { name: 'Cancel', exact: true })
  await expect(cancel).toBeFocused()
  await page.keyboard.press('Shift+Tab')
  await page.keyboard.press('Tab')
  await expect(cancel).toBeFocused()
  await page.keyboard.press('Enter')
  await expect(close).toBeFocused()
  expect(state.calls.filter((call) => call.includes('/close'))).toHaveLength(0)
})

for (const width of [390, 768, 1440]) {
  test(`login and long OIDC identifiers reflow at ${width}px in all languages`, async ({ page }, testInfo) => {
    await freezeVisualTime(page)
    await page.setViewportSize({ width, height: 950 })
    await mockConsole(page, { signedIn: false })
    await page.route('**/auth/oidc/pending', (route) => route.fulfill({ json: {
      issuer: `https://identity.example.test/${'organization'.repeat(16)}`,
      subject: `${'long-account-name'.repeat(10)}@example.test`, can_create: true,
    } }))
    for (const locale of ['en', 'zh-TW', 'ja']) {
      await seedAppearance(page, 'day', false, locale)
      await page.goto('/console/overview')
      await expect(page.locator('input[autocomplete="username"]')).toBeVisible()
      await noPageOverflow(page)
      await capture(page, testInfo, `login-${width}-${locale}`)
      const result = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa']).analyze()
      expect(result.violations, JSON.stringify(result.violations, null, 2)).toEqual([])
      await page.goto('/console/link')
      await expect(page.locator('.link form')).toBeVisible()
      await noPageOverflow(page)
    }
  })
}
