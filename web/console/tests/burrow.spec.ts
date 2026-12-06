import { test, expect } from '@playwright/test'
import { chooseAppearance, mockConsole, seedAppearance } from './fixtures'

const expectedScheme = {
  dawn: 'light',
  day: 'light',
  dusk: 'dark',
  night: 'dark',
} as const

test('burrow scene switches layers and color scheme across all four phases', async ({ page }) => {
  await seedAppearance(page, 'dawn', true)
  await mockConsole(page, { signedIn: false })
  await page.goto('/console/overview')

  for (const phase of ['dawn', 'day', 'dusk', 'night'] as const) {
    if (phase !== 'dawn') await chooseAppearance(page, phase)
    await expect(page.locator('html')).toHaveAttribute('data-daylight', phase)
    await expect(page.locator('.burrow-art__backdrop')).toHaveAttribute('src', `/console/burrow/${phase}-backdrop.webp`)
    await expect(page.locator('.burrow-art__pangolin')).toHaveAttribute('src', `/console/burrow/${phase}-pangolin.webp`)
    const loaded = await page.locator('.burrow-art__layer').evaluateAll((imgs) =>
      (imgs as HTMLImageElement[]).every((img) => img.complete && img.naturalWidth > 0 && img.naturalHeight > 0),
    )
    expect(loaded).toBe(true)
    const scheme = await page.locator('html').evaluate((el) => getComputedStyle(el).colorScheme)
    expect(scheme).toBe(expectedScheme[phase])
    if (phase === 'day') await expect(page.locator('.burrow-art__zzz')).toBeVisible()
    else await expect(page.locator('.burrow-art__zzz')).toHaveCount(0)
  }
})

test('brand mark loads on login and navigation without broken images', async ({ page }) => {
  await seedAppearance(page, 'day')
  await mockConsole(page, { signedIn: false })
  await page.goto('/console/overview')
  const loginMark = page.locator('.login-brand__mark')
  await expect(loginMark).toBeVisible()
  expect(await loginMark.evaluate((img: HTMLImageElement) => img.complete && img.naturalWidth > 0)).toBe(true)

  await page.locator('input[autocomplete="username"]').fill('morgan')
  await page.locator('input[autocomplete="current-password"]').fill('test-password')
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  const navMark = page.locator('.nav-mark')
  await expect(navMark).toBeVisible()
  expect(await navMark.evaluate((img: HTMLImageElement) => img.complete && img.naturalWidth > 0)).toBe(true)
})
