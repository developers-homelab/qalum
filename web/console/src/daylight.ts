// The four-time theme follows the local clock, the sun at a stored position, or
// the user's fixed selection. It drives both the semantic palette and the
// pangolin burrow scene, never service health and never a network fetch.
import { ref, watch } from 'vue'
import { appearance } from './appearance'
import { storedLocation, usableLocation } from './location'
import { solarPhaseAt } from './solar'
import { refreshTimeZone, timeZonePosition } from './timezone'
import { paintLight } from './lighting'

export type Phase = 'dawn' | 'day' | 'dusk' | 'night'
const BOUNDARIES: { phase: Phase; from: number; to: number }[] = [
  { phase: 'dawn', from: 5, to: 8 },
  { phase: 'day', from: 8, to: 17 },
  { phase: 'dusk', from: 17, to: 21 },
  { phase: 'night', from: 21, to: 29 },
]
// Keep in sync with public/appearance-init.js and styles/tokens.semantic.css.
export const PHASE_BACKGROUNDS: Record<Phase, string> = {
  dawn: '#eff5fb',
  day: '#f3f7fb',
  dusk: '#281929',
  night: '#101b2e',
}

export const phase = ref<Phase>('day')
export const progress = ref(0.5)
export const previewMinute = ref<number | null>(null)
export function previewDaylight(minute: number | null): void { previewMinute.value = minute }
// Retained for existing consumers; activity does not alter scenery motion.
export const liveCount = ref(0)

export function phaseAt(now: Date): { phase: Phase; progress: number } {
  let hour = now.getHours() + now.getMinutes() / 60 + now.getSeconds() / 3600
  if (hour < 5) hour += 24
  const band = BOUNDARIES.find((item) => hour >= item.from && hour < item.to)!
  return { phase: band.phase, progress: (hour - band.from) / (band.to - band.from) }
}

function untilBoundary(now: Date): number {
  // Use local Date boundaries to account for daylight-saving changes.
  const nextHour = [5, 8, 17, 21].find((boundary) => boundary > now.getHours())
  const next = new Date(now)
  if (nextHour === undefined) next.setDate(next.getDate() + 1)
  next.setHours(nextHour ?? 5, 0, 0, 0)
  return Math.max(1, next.getTime() - now.getTime())
}

/** The phase to show now, and how long until it may change (null when no change is due). */
function resolve(now: Date): { phase: Phase; progress: number; wait: number | null } {
  if (previewMinute.value !== null) {
    const minute = Math.max(0, Math.min(1439, previewMinute.value))
    const band = minute < 300 || minute >= 1140 ? 'night' : minute < 420 ? 'dawn' : minute < 1020 ? 'day' : 'dusk'
    const ranges = { dawn: [300, 420], day: [420, 1020], dusk: [1020, 1140], night: [1140, 1740] }
    const [a, b] = ranges[band]
    return { phase: band, progress: ((minute < 300 ? minute + 1440 : minute) - a) / (b - a), wait: null }
  }
  const choice = appearance.value.daylight
  if (choice !== 'auto' && choice !== 'location') return { phase: choice, progress: 0.5, wait: null }
  // Without a usable position the location choice follows the local clock.
  const place = (choice === 'location' ? usableLocation(storedLocation.value) : null) ?? timeZonePosition.value
  if (!place) return { ...phaseAt(now), wait: untilBoundary(now) }
  const sun = solarPhaseAt(now, place.lat, place.lon)
  // One second past the change keeps the new phase clear of rounding.
  return { phase: sun.phase, progress: sun.progress, wait: sun.next === null ? null : sun.next - now.getTime() + 1000 }
}

export function startDaylight(): () => void {
  let timer: number | undefined
  const sync = () => {
    window.clearTimeout(timer)
    const root = document.documentElement
    root.dataset.visibility = document.visibilityState === 'hidden' ? 'hidden' : 'visible'
    const now = new Date()
    refreshTimeZone()
    const choice = appearance.value.daylight
    const current = resolve(now)
    phase.value = current.phase
    progress.value = current.progress
    root.dataset.daylight = current.phase
    const background = paintLight(current.phase, current.progress)
    // CSSOM property writes satisfy the existing style-src 'self' policy.
    root.style.backgroundColor = background
    root.style.colorScheme = current.phase === 'dusk' || current.phase === 'night' ? 'dark' : 'light'
    root.style.setProperty('--day-progress', String(Math.round(current.progress * 64) / 64))
    const meta = document.querySelector<HTMLMetaElement>('meta[name="theme-color"]')
    if (meta) meta.content = background
    if ((choice === 'auto' || choice === 'location') && document.visibilityState !== 'hidden') {
      timer = window.setTimeout(sync, Math.min(current.wait ?? Infinity, 60 * 1000))
    }
  }
  const stop = watch([() => appearance.value.daylight, storedLocation, previewMinute], sync, { flush: 'sync' })
  document.addEventListener('visibilitychange', sync)
  sync()
  return () => {
    window.clearTimeout(timer)
    stop()
    document.removeEventListener('visibilitychange', sync)
  }
}

export function reportLiveCount(count: number): void {
  liveCount.value = Number.isFinite(count) ? Math.max(0, count) : 0
}
