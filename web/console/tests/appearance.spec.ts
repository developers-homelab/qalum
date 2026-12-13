import { test, expect, type Page } from '@playwright/test'
import AxeBuilder from '@axe-core/playwright'
import { appearanceKey, capture, chooseAppearance, freezeVisualTime, mockConsole, noPageOverflow, seedAppearance } from './fixtures'
import { solarChanges, solarPhase } from '../src/solar'

const phases = ['dawn', 'day', 'dusk', 'night'] as const

for (const phase of phases) {
  for (const screen of ['login', 'overview'] as const) {
    test(`${screen}: ${phase}`, async ({ page }, testInfo) => {
      await freezeVisualTime(page)
      const pageErrors: string[] = []
      page.on('pageerror', (error) => pageErrors.push(error.message))
      await seedAppearance(page, phase)
      await mockConsole(page, { signedIn: screen !== 'login' })
      await page.addInitScript(() => {
        (window as any).__cspViolations = []
        document.addEventListener('securitypolicyviolation', (event) => (window as any).__cspViolations.push(`${event.violatedDirective}: ${event.blockedURI}`))
      })
      const response = await page.goto('/console/overview')
      expect(response?.headers()['content-security-policy']).toContain("script-src 'self'; style-src 'self'")
      expect(response?.headers()['content-security-policy']).not.toContain('unsafe-inline')
      await expect(page.locator('h1')).toBeVisible()
      if (screen === 'overview') await expect(page.getByText('harbor-tpe-01', { exact: false }).first()).toBeVisible()
      else await expect(page.locator('input[autocomplete="username"]')).toBeVisible()
      await expect(page.locator('html')).toHaveAttribute('data-daylight', phase)
      await expect(page.getByTestId('appearance-trigger')).toBeVisible()
      await noPageOverflow(page)
      await page.waitForLoadState('networkidle')
      if (screen === 'login') {
        await expect(page.locator('.burrow-art__backdrop')).toHaveAttribute('src', `/console/burrow/${phase}-backdrop.webp`)
        await expect(page.locator('.burrow-art__pangolin')).toHaveAttribute('src', `/console/burrow/${phase}-pangolin.webp`)
      } else {
        await expect(page.locator(`.habitat [data-pose=${phase}] image`)).toHaveAttribute('href', `/console/burrow/${phase}-pangolin.webp`)
      }
      await capture(page, testInfo, `${screen}-${phase}`)
      expect(pageErrors).toEqual([])
      expect(await page.evaluate(() => (window as any).__cspViolations)).toEqual([])
      const result = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa']).analyze()
      expect(result.violations, JSON.stringify(result.violations, null, 2)).toEqual([])
    })
  }
}

test('appearance persists through reload and logout without losing form input', async ({ page }) => {
  await mockConsole(page, { signedIn: false })
  await page.goto('/console/overview')
  await page.locator('input[autocomplete="username"]').fill('morgan')
  await page.locator('input[autocomplete="current-password"]').fill('test-password')
  await chooseAppearance(page, 'dusk')
  await expect(page.locator('input[autocomplete="username"]')).toHaveValue('morgan')
  await expect(page.locator('input[autocomplete="current-password"]')).toHaveValue('test-password')
  await expect(page.getByTestId('appearance-trigger')).toBeFocused()
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  await expect(page.getByRole('heading', { name: 'Overview', exact: true })).toBeVisible()
  await page.getByRole('button', { name: 'Sign out', exact: true }).click()
  await expect(page.locator('input[autocomplete="username"]')).toBeVisible()
  await page.reload()
  await expect(page.locator('html')).toHaveAttribute('data-daylight', 'dusk')
  expect(await page.evaluate((key) => JSON.parse(localStorage.getItem(key)!), appearanceKey)).toMatchObject({ daylight: 'dusk' })
})

test('appearance works for this visit when localStorage is unavailable', async ({ page }) => {
  await page.addInitScript(() => {
    Object.defineProperty(window, 'localStorage', { get() { throw new DOMException('Storage disabled', 'SecurityError') } })
  })
  await mockConsole(page, { signedIn: false })
  await page.goto('/console/overview')
  await chooseAppearance(page, 'night')
  await expect(page.locator('html')).toHaveAttribute('data-daylight', 'night')
})

test('invalid stored preferences safely use the defaults', async ({ page }) => {
  await page.addInitScript((key) => localStorage.setItem(key, '{broken'), appearanceKey)
  await mockConsole(page, { signedIn: false })
  await page.goto('/console/overview')
  await expect(page.locator('html')).toHaveAttribute('data-daylight', /^(dawn|day|dusk|night)$/)
  await expect(page.locator('h1')).toBeVisible()
})

const zoneChanges = solarChanges(Date.parse('2026-11-09T04:00Z'), 25.05, 121.5)
  .filter(at => new Date(at + 8 * 3600_000).toISOString().startsWith('2026-11-09'))
for (const at of zoneChanges) {
  const before = solarPhase(at - 2000, 25.05, 121.5), after = solarPhase(at + 2000, 25.05, 121.5)
  test(`automatic timezone daylight changes from ${before} to ${after}`, async ({ page }) => {
    await page.clock.install({ time: new Date(at - 1500) })
    await seedAppearance(page, 'auto')
    await mockConsole(page, { signedIn: false })
    await page.goto('/console/overview')
    await expect(page.locator('html')).toHaveAttribute('data-daylight', before)
    await page.clock.fastForward(3500)
    await expect(page.locator('html')).toHaveAttribute('data-daylight', after)
  })
}

test('fixed daylight ignores the clock; visibility restoration corrects automatic daylight', async ({ page }) => {
  await page.clock.install({ time: new Date('2026-09-10T07:59:59+08:00') })
  await seedAppearance(page, 'night')
  await mockConsole(page, { signedIn: false })
  await page.goto('/console/overview')
  await page.clock.fastForward(2000)
  await expect(page.locator('html')).toHaveAttribute('data-daylight', 'night')
  await chooseAppearance(page, 'auto')
  await expect(page.locator('html')).toHaveAttribute('data-daylight', 'day')
  await page.evaluate(() => {
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'hidden' })
    document.dispatchEvent(new Event('visibilitychange'))
  })
  await expect(page.locator('html')).toHaveAttribute('data-visibility', 'hidden')
  await page.clock.setSystemTime(new Date('2026-09-10T18:00:00+08:00'))
  await page.evaluate(() => {
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'visible' })
    document.dispatchEvent(new Event('visibilitychange'))
  })
  await expect(page.locator('html')).toHaveAttribute('data-daylight', 'dusk')
})

test('system reduced motion and the appearance switch both stop animation', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' })
  await seedAppearance(page, 'day', true)
  await mockConsole(page, { signedIn: false })
  await page.goto('/console/overview')
  await expect(page.locator('html')).toHaveAttribute('data-motion', 'reduced')
  await page.emulateMedia({ reducedMotion: 'no-preference' })
  await expect(page.locator('html')).toHaveAttribute('data-motion', 'full')
  await page.getByTestId('appearance-trigger').click()
  await page.getByTestId('appearance-motion').uncheck()
  await page.keyboard.press('Escape')
  await expect(page.locator('html')).toHaveAttribute('data-motion', 'reduced')
  await expect(page.getByTestId('appearance-trigger')).toBeFocused()
  const running = await page.evaluate(() => document.getAnimations().filter((animation) => animation.playState === 'running' && animation.effect?.getTiming().iterations === Infinity).length)
  expect(running).toBe(0)
})

test('saved phase reaches the canvas before the application stylesheet loads', async ({ page }) => {
  await seedAppearance(page, 'night')
  await mockConsole(page, { signedIn: false })
  let release!: () => void
  const hold = new Promise<void>((resolve) => { release = resolve })
  await page.route('**/*.css', async (route) => { await hold; await route.continue() })
  await page.goto('/console/overview', { waitUntil: 'commit' })
  try {
    await expect(page.locator('html')).toHaveAttribute('data-daylight', 'night')
    expect(await page.locator('html').evaluate((element) => getComputedStyle(element).colorScheme)).toBe('dark')
    expect(await page.locator('html').evaluate((element) => getComputedStyle(element).backgroundColor)).toBe('rgb(16, 27, 46)')
  } finally { release() }
  await expect(page.locator('h1')).toBeVisible()
  // The browser paints the open list from each option's own colors, so every
  // option must state the theme's surface and text rather than inherit.
  const option = page.locator('.login-language option').first()
  expect(await option.evaluate((element) => [getComputedStyle(element).backgroundColor, getComputedStyle(element).color])).toEqual(['rgb(24, 41, 64)', 'rgb(230, 239, 248)'])
})

// Taipei at 20:04 in late October: the local-time bands say dusk, the sun says night.
const taipei = { latitude: 25.033, longitude: 121.5654 }
const lateOctoberEvening = new Date('2026-10-28T20:04:00+08:00')
const locationKey = 'qalum.console.location'

async function seedLocation(page: Page, timeZone = 'Asia/Taipei') {
  await page.addInitScript(({ appearanceKey, locationKey, timeZone }) => {
    localStorage.setItem(appearanceKey, JSON.stringify({ version: 1, daylight: 'location', motion: false }))
    localStorage.setItem(locationKey, JSON.stringify({ version: 1, lat: 25, lon: 121.6, timeZone }))
  }, { appearanceKey, locationKey, timeZone })
}

test('location daylight follows the sun where the device is, and leaving it forgets the position', async ({ page, context }) => {
  await context.grantPermissions(['geolocation'])
  await context.setGeolocation(taipei)
  await page.clock.install({ time: lateOctoberEvening })
  await mockConsole(page, { signedIn: false })
  await page.goto('/console/overview')
  await expect(page.locator('html')).toHaveAttribute('data-daylight', 'night')
  await page.getByTestId('appearance-trigger').click()
  await page.locator('.appearance-daylight input[value="location"]').check()
  await expect(page.getByTestId('appearance-location-status')).toHaveText(/sunrise and sunset/)
  await expect(page.locator('html')).toHaveAttribute('data-daylight', 'night')
  // Rounded to one decimal place before it is stored, and kept with its time zone.
  expect(await page.evaluate((key) => JSON.parse(localStorage.getItem(key)!), locationKey)).toEqual({ version: 2, source: 'device', lat: 25, lon: 121.6, timeZone: 'Asia/Taipei' })
  const result = await new AxeBuilder({ page }).include('.appearance-dialog').withTags(['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa']).analyze()
  expect(result.violations, JSON.stringify(result.violations, null, 2)).toEqual([])
  await page.getByTestId('appearance-close').click()
  await page.reload()
  await expect(page.locator('html')).toHaveAttribute('data-daylight', 'night')
  await chooseAppearance(page, 'auto')
  await expect(page.locator('html')).toHaveAttribute('data-daylight', 'night')
  expect(await page.evaluate((key) => localStorage.getItem(key), locationKey)).toBeNull()
})

test('location daylight changes when the sun crosses the twilight edge', async ({ page }) => {
  // Civil dusk in Taipei ends at about 17:40 that day.
  await page.clock.install({ time: new Date('2026-10-28T17:35:00+08:00') })
  await seedLocation(page)
  await mockConsole(page, { signedIn: false })
  await page.goto('/console/overview')
  await expect(page.locator('html')).toHaveAttribute('data-daylight', 'dusk')
  await page.clock.fastForward('06:00')
  await expect(page.locator('html')).toHaveAttribute('data-daylight', 'night')
})

test('a stored position names the phase before the application starts', async ({ page }) => {
  await page.clock.install({ time: lateOctoberEvening })
  await seedLocation(page)
  await mockConsole(page, { signedIn: false })
  let release!: () => void
  const hold = new Promise<void>((resolve) => { release = resolve })
  await page.route('**/assets/*.js', async (route) => { await hold; await route.continue() })
  await page.goto('/console/overview', { waitUntil: 'commit' })
  try {
    await expect(page.locator('html')).toHaveAttribute('data-daylight', 'night')
    await expect(page.locator('h1')).toHaveCount(0)
  } finally { release() }
  await expect(page.locator('h1')).toBeVisible()
  await expect(page.locator('html')).toHaveAttribute('data-daylight', 'night')
})

test('refused location access falls back to local time and says so', async ({ page }) => {
  await page.clock.install({ time: lateOctoberEvening })
  await mockConsole(page, { signedIn: false })
  await page.goto('/console/overview')
  await page.getByTestId('appearance-trigger').click()
  await page.locator('.appearance-daylight input[value="location"]').check()
  await expect(page.getByTestId('appearance-location-status')).toHaveText(/not allowed location access/)
  await expect(page.locator('html')).toHaveAttribute('data-daylight', 'night')
  expect(await page.evaluate((key) => localStorage.getItem(key), locationKey)).toBeNull()
  await expect(page.locator('.appearance-daylight input[value="location"]')).toBeChecked()
})

test('a position from another time zone is not used, and is refreshed only where already allowed', async ({ page, context }) => {
  await page.clock.install({ time: lateOctoberEvening })
  await seedLocation(page, 'Europe/London')
  await mockConsole(page, { signedIn: false })
  await page.goto('/console/overview')
  await expect(page.locator('html')).toHaveAttribute('data-daylight', 'night')
  await page.getByTestId('appearance-trigger').click()
  await expect(page.getByTestId('appearance-location-status')).toHaveText(/No position yet/)
  await context.grantPermissions(['geolocation'])
  await context.setGeolocation(taipei)
  await page.reload()
  await expect(page.locator('html')).toHaveAttribute('data-daylight', 'night')
  expect(await page.evaluate((key) => JSON.parse(localStorage.getItem(key)!).timeZone, locationKey)).toBe('Asia/Taipei')
})
