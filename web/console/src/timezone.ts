import { computed, ref } from 'vue'
type Points = Record<string, number[]>
declare global {
  var __qalumTimeZonePoints: Points | undefined
  var __qalumInferTimeZone: ((zone: string) => string | null) | undefined
}

export function timezonePosition(zone: string, points: Points = globalThis.__qalumTimeZonePoints ?? {}): { lat: number; lon: number } | null {
  // The blocking bootstrap publishes this local table once; avoid transmitting
  // a duplicate copy in the application bundle.
  const point = Object.hasOwn(points, zone) ? points[zone] : undefined
  return point ? { lat: point[0], lon: point[1] } : null
}
const readZone = () => { try { return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC' } catch { return 'UTC' } }
const zone = ref(readZone())
export const browserTimeZone = computed(() => zone.value)
/** A nonzero `Etc/GMT±N` is an offset, not a place: Windows reports one when
 * the time zone disables daylight-saving adjustment (`tzutil /g` ends in
 * `_dstoff`), and the scenery then uses the offset's equatorial point. */
export const fixedOffsetTimeZone = computed(() => /^Etc\/GMT[+-][1-9]\d?$/.test(zone.value))
/** The place guessed for a fixed offset from the preferred languages' regions,
 * or null. The blocking bootstrap defines the guess; Vue reuses it so the first
 * paint and the application never disagree. */
export const inferredTimeZone = computed(() => globalThis.__qalumInferTimeZone?.(zone.value) ?? null)
export const timeZonePosition = computed(() => timezonePosition(inferredTimeZone.value ?? zone.value))
/** Recheck on the existing daylight timer/visibility path. */
export function refreshTimeZone() { zone.value = readZone() }
