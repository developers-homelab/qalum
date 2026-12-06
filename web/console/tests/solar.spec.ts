import { readFileSync } from 'node:fs'
import { test, expect } from '@playwright/test'
import { solarChanges, solarPhase, solarPhaseAt } from '../src/solar'

const MINUTE = 60_000

// Civil twilight (sun 6° below the horizon) from the US Naval Observatory,
// aa.usno.navy.mil/api/rstt/oneday with tz=0, retrieved 2026-10-28.
const civilTwilight = [
  ['Taipei', 25.03, 121.56, '2026-10-28T09:40Z', 'dusk', 'night'],
  ['Taipei', 25.03, 121.56, '2026-10-28T21:36Z', 'night', 'dawn'],
  ['Taipei', 25.03, 121.56, '2026-06-21T11:12Z', 'dusk', 'night'],
  ['Taipei', 25.03, 121.56, '2026-06-21T20:39Z', 'night', 'dawn'],
  ['London', 51.51, -0.13, '2026-12-21T07:23Z', 'night', 'dawn'],
  ['London', 51.51, -0.13, '2026-12-21T16:34Z', 'dusk', 'night'],
  ['London', 51.51, -0.13, '2026-06-21T02:55Z', 'night', 'dawn'],
  ['London', 51.51, -0.13, '2026-06-21T21:09Z', 'dusk', 'night'],
  ['Tromsø', 69.65, 18.96, '2026-10-28T05:43Z', 'night', 'dawn'],
  ['Tromsø', 69.65, 18.96, '2026-10-28T15:12Z', 'dusk', 'night'],
  ['Sydney', -33.87, 151.21, '2026-12-21T09:35Z', 'dusk', 'night'],
  ['Sydney', -33.87, 151.21, '2026-12-21T18:12Z', 'night', 'dawn'],
  ['Equator', 0, -78.5, '2026-03-20T10:57Z', 'night', 'dawn'],
  ['Equator', 0, -78.5, '2026-03-20T23:45Z', 'dusk', 'night'],
] as const

for (const [place, lat, lon, reference, before, after] of civilTwilight) {
  test(`solar: ${place} turns ${before} into ${after} within three minutes of ${reference}`, () => {
    const time = Date.parse(reference)
    const nearest = solarChanges(time, lat, lon).reduce((best, at) => Math.abs(at - time) < Math.abs(best - time) ? at : best)
    expect(Math.abs(nearest - time)).toBeLessThanOrEqual(3 * MINUTE)
    expect(solarPhase(nearest - MINUTE, lat, lon)).toBe(before)
    expect(solarPhase(nearest + MINUTE, lat, lon)).toBe(after)
  })
}

test('solar: Taipei at 20:04 in late October is night, unlike the fixed local-time bands', () => {
  const at = (local: string) => solarPhaseAt(new Date(`2026-10-28T${local}+08:00`), 25.03, 121.56).phase
  expect([at('06:00:00'), at('12:00:00'), at('17:00:00'), at('20:04:00')]).toEqual(['dawn', 'day', 'dusk', 'night'])
})

test('solar: the pre-paint script names the same phase as the application', () => {
  // public/appearance-init.js is a classic script that cannot import solar.ts,
  // so its copy is lifted out and compared on many deterministic inputs.
  const source = readFileSync(new URL('../public/appearance-init.js', import.meta.url), 'utf8')
  const body = source.slice(source.indexOf('function sunPhase'), source.indexOf('var root = document'))
  const sunPhase = new Function(`${body}; return sunPhase`)() as (time: number, lat: number, lon: number) => string
  let seed = 42
  const next = () => (seed = (seed * 1103515245 + 12345) % 2147483648) / 2147483648
  const mismatches: string[] = []
  for (let i = 0; i < 20_000; i++) {
    const time = Date.UTC(2024, 0, 1) + next() * 5 * 365 * 86_400_000, lat = next() * 180 - 90, lon = next() * 360 - 180
    if (sunPhase(time, lat, lon) !== solarPhase(time, lat, lon)) mismatches.push(`${lat},${lon} ${new Date(time).toISOString()}`)
  }
  expect(mismatches).toEqual([])
})

test('solar: the reported next change is where the phase actually changes, everywhere and all year', () => {
  const places = [[-78, 166.7], [-66, -150], [-33.87, 151.21], [0, -78.5], [25.03, 121.56], [51.51, -0.13], [66, 25.7], [69.65, 18.96], [78.2, 15.6]]
  const failures: string[] = []
  for (const [lat, lon] of places) {
    for (let day = 0; day < 366; day += 3) {
      // A different time of day on each sample covers every hour of the solar day.
      const time = Date.UTC(2026, 0, 1) + day * 86_400_000 + ((day * 7919) % 1440) * MINUTE
      const { phase, progress, next } = solarPhaseAt(new Date(time), lat, lon)
      const label = `${lat},${lon} ${new Date(time).toISOString()}`
      if (progress < 0 || progress > 1) failures.push(`${label}: progress ${progress}`)
      const until = next ?? time + 12 * 60 * MINUTE
      for (let at = time; at < until - 1000; at += 5 * MINUTE) {
        if (solarPhase(at, lat, lon) !== phase) { failures.push(`${label}: ${phase} became ${solarPhase(at, lat, lon)} before the reported change`); break }
      }
      if (next !== null && solarPhase(next + 1000, lat, lon) === phase) failures.push(`${label}: still ${phase} a second after ${new Date(next).toISOString()}`)
      for (const at of solarChanges(time, lat, lon)) {
        if (solarPhase(at - 1000, lat, lon) === solarPhase(at + 1000, lat, lon)) failures.push(`${label}: no change at ${new Date(at).toISOString()}`)
      }
    }
  }
  expect(failures).toEqual([])
})
