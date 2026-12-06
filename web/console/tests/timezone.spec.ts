import { readFileSync } from 'node:fs'
import { test, expect } from '@playwright/test'
import { mockConsole, seedAppearance } from './fixtures'
import { timezonePosition } from '../src/timezone'
import { solarPhase } from '../src/solar'

const points = JSON.parse(readFileSync(new URL('../src/timezone-points.json', import.meta.url), 'utf8')) as Record<string, number[]>

test('timezone coordinates cover IANA aliases, fixed offsets and identical bootstrap data', () => {
  expect(timezonePosition('Asia/Taipei', points)).toEqual({ lat: 25.05, lon: 121.5 })
  expect(timezonePosition('Australia/Sydney', points)?.lat).toBeLessThan(0)
  expect(timezonePosition('US/Eastern', points)).toEqual(timezonePosition('America/New_York', points))
  expect(timezonePosition('Asia/Calcutta', points)).toEqual(timezonePosition('Asia/Kolkata', points))
  expect(timezonePosition('Etc/GMT-8', points)).toEqual({ lat: 0, lon: 120 })
  expect(timezonePosition('UTC', points)).toEqual({ lat: 0, lon: 0 })
  expect(timezonePosition('Invalid/Zone', points)).toBeNull()
  expect(timezonePosition('__proto__', points)).toBeNull()
  const bootstrap = readFileSync(new URL('../public/appearance-init.js', import.meta.url), 'utf8')
  expect(JSON.parse(bootstrap.match(/var timeZonePoints = (\{[^\n]+\})/)![1])).toEqual(points)
  expect(Object.values(points).every(([lat, lon]) => Number.isFinite(lat) && Math.abs(lat) <= 90 && Number.isFinite(lon) && Math.abs(lon) <= 180)).toBe(true)
})

for (const zone of ['Asia/Taipei', 'America/New_York', 'Australia/Sydney']) {
  test(`local time uses timezone coordinates before first paint: ${zone}`, async ({ browser }) => {
    const context = await browser.newContext({ timezoneId: zone, reducedMotion: 'reduce' })
    try {
      const page = await context.newPage(), time = Date.parse('2026-11-09T08:00Z')
      await page.clock.setFixedTime(new Date(time))
      await seedAppearance(page, 'auto', false)
      await mockConsole(page, { signedIn: false })
      const place = timezonePosition(zone, points)!, expected = solarPhase(time, place.lat, place.lon)
      let release!: () => void
      const hold = new Promise<void>(resolve => { release = resolve })
      await page.route('**/assets/*.js', async route => { await hold; await route.continue() })
      await page.goto('http://127.0.0.1:' + (process.env.QALUM_TEST_PORT || '4186') + '/console/overview', { waitUntil: 'commit' })
      try { await expect(page.locator('html')).toHaveAttribute('data-daylight', expected) } finally { release() }
      await expect(page.locator('html')).toHaveAttribute('data-daylight', expected)
      await page.getByTestId('appearance-trigger').click()
      await expect(page.getByTestId('appearance-light-settings')).toContainText(zone)
      expect(await page.evaluate(() => localStorage.getItem('qalum.console.location'))).toBeNull()
    } finally { await context.close() }
  })
}
