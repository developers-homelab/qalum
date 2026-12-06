// Sun position for the "location" daylight choice, from NOAA's general solar
// position equations (gml.noaa.gov/grad/solcalc/solareqns.PDF). Their civil
// twilight times agree with the US Naval Observatory's to about two minutes,
// far finer than a change of scenery needs. Pure functions only: no clock,
// storage or network. Keep solarPhase in sync with public/appearance-init.js.
import type { Phase } from './daylight'

/** Degrees below and above the horizon that bound dawn and dusk (civil twilight). */
export const TWILIGHT = 6

const RAD = Math.PI / 180
const DAY = 86_400_000
// The hour angle advances one degree every four minutes.
const MS_PER_DEGREE = 240_000

const wrap = (degrees: number) => ((degrees % 360) + 540) % 360 - 180

/**
 * Equation of time in minutes and declination in radians at an instant. The
 * fraction of the year counts from 00:00 UTC on 1 January: counting from noon
 * instead put Tromsø's October twilight 4.5 minutes from the Naval
 * Observatory's rather than 2.6.
 */
function terms(time: number): { eqtime: number; decl: number } {
  const year = new Date(time).getUTCFullYear()
  const start = Date.UTC(year, 0, 1)
  const g = 2 * Math.PI * ((time - start) / DAY) / ((Date.UTC(year + 1, 0, 1) - start) / DAY)
  return {
    eqtime: 229.18 * (0.000075 + 0.001868 * Math.cos(g) - 0.032077 * Math.sin(g)
      - 0.014615 * Math.cos(2 * g) - 0.040849 * Math.sin(2 * g)),
    decl: 0.006918 - 0.399912 * Math.cos(g) + 0.070257 * Math.sin(g)
      - 0.006758 * Math.cos(2 * g) + 0.000907 * Math.sin(2 * g)
      - 0.002697 * Math.cos(3 * g) + 0.00148 * Math.sin(3 * g),
  }
}

/** Degrees from solar noon in [-180, 180): negative before noon, positive after. */
function hourAngle(time: number, lon: number, eqtime = terms(time).eqtime): number {
  const minutes = (((time % DAY) + DAY) % DAY) / 60_000
  return wrap((minutes + eqtime) / 4 + lon - 180)
}

/** Sun elevation in degrees above the horizon, and its hour angle. */
export function solarPosition(time: number, lat: number, lon: number): { elevation: number; hourAngle: number } {
  const { eqtime, decl } = terms(time)
  const hour = hourAngle(time, lon, eqtime)
  const phi = lat * RAD
  const cosZenith = Math.sin(phi) * Math.sin(decl) + Math.cos(phi) * Math.cos(decl) * Math.cos(hour * RAD)
  return { elevation: 90 - Math.acos(Math.max(-1, Math.min(1, cosZenith))) / RAD, hourAngle: hour }
}

/** Twilight before solar noon is dawn and after it is dusk, so polar twilight that spans midnight changes name there. */
export function solarPhase(time: number, lat: number, lon: number): Phase {
  const { elevation, hourAngle: hour } = solarPosition(time, lat, lon)
  if (elevation < -TWILIGHT) return 'night'
  if (elevation >= TWILIGHT) return 'day'
  return hour < 0 ? 'dawn' : 'dusk'
}

/** Hour angle at which the sun reaches an elevation, or null when it stays above or below it all day. */
function hourAngleAt(elevation: number, lat: number, decl: number): number | null {
  const phi = lat * RAD
  const x = (Math.sin(elevation * RAD) - Math.sin(phi) * Math.sin(decl)) / (Math.cos(phi) * Math.cos(decl))
  return x >= -1 && x <= 1 ? Math.acos(x) / RAD : null
}

/** The instant nearest `start` at which the hour angle reaches `target`; it converges in a few steps. */
function solve(start: number, lon: number, target: (time: number) => number | null): number | null {
  let time = start
  for (let i = 0; i < 8; i++) {
    const goal = target(time)
    if (goal === null) return null
    const step = wrap(goal - hourAngle(time, lon)) * MS_PER_DEGREE
    time += step
    if (Math.abs(step) < 100) break
  }
  return time
}

/** Instants within about a day either side of `time` at which the phase changes, in order. */
export function solarChanges(time: number, lat: number, lon: number): number[] {
  const noon = solve(time, lon, () => 0)!
  const candidates: (number | null)[] = []
  for (const day of [-1, 0, 1]) {
    const dayNoon = solve(noon + day * DAY, lon, () => 0)!
    // Solar noon and midnight change dawn into dusk when the sun is in twilight then.
    // Start the midnight from twelve hours on: an exact 180° step could go either way.
    candidates.push(dayNoon, solve(dayNoon + DAY / 2, lon, () => 180))
    for (const side of [-1, 1]) {
      for (const edge of [-TWILIGHT, TWILIGHT]) {
        const target = (at: number) => {
          const angle = hourAngleAt(edge, lat, terms(at).decl)
          return angle === null ? null : side * angle
        }
        // Near the poles the sun can graze an edge around midnight while
        // noon's declination says it never gets there, so retry from midnight.
        candidates.push(solve(dayNoon, lon, target) ?? solve(dayNoon + side * DAY / 2, lon, target))
      }
    }
  }
  return candidates
    .filter((at): at is number => at !== null && solarPhase(at - 30_000, lat, lon) !== solarPhase(at + 30_000, lat, lon))
    .sort((a, b) => a - b)
}

/** Phase now, progress through it, and when it next changes (null when no change is due for at least half a day). */
export function solarPhaseAt(now: Date, lat: number, lon: number): { phase: Phase; progress: number; next: number | null } {
  const time = now.getTime()
  const changes = solarChanges(time, lat, lon)
  const next = changes.find((at) => at > time) ?? null
  const previous = changes.filter((at) => at <= time).pop()
  const progress = previous !== undefined && next !== null ? (time - previous) / (next - previous) : 0.5
  return { phase: solarPhase(time, lat, lon), progress, next }
}
