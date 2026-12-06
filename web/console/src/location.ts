// The "location" choice keeps device or manual coordinates in this browser only.
// Nothing sends it anywhere: the console's connect-src 'self' would refuse an
// outside host, and no console API accepts it. The console asks for a position
// only when the user chooses this option or presses its update button.
import { computed, readonly, ref, watch } from 'vue'
import { appearance, setAppearance } from './appearance'

export interface StoredLocation {
  version: 2
  lat: number
  lon: number
  source: 'device' | 'manual'
  /** Device positions only: a different time zone invalidates the saved position. */
  timeZone?: string
}
export type LocationStatus = 'ready' | 'manual' | 'manual_denied' | 'manual_unavailable' | 'locating' | 'missing' | 'denied' | 'unavailable'

export const LOCATION_STORAGE_KEY = 'qalum.console.location'
// One decimal place is about 11 km: a few seconds of sunrise, and no street address.
const round = (degrees: number) => Math.round(degrees * 10) / 10

export function currentTimeZone(): string {
  try { return Intl.DateTimeFormat().resolvedOptions().timeZone ?? '' }
  catch { return '' }
}

// Keep this contract in sync with the blocking public/appearance-init.js.
export function parseLocation(value: string | null): StoredLocation | null {
  try {
    const saved: unknown = value ? JSON.parse(value) : null
    if (!saved || typeof saved !== 'object') return null
    const data = saved as Record<string, unknown>
    const { lat, lon, timeZone } = data
    if (typeof lat !== 'number' || typeof lon !== 'number' || !Number.isFinite(lat) || !Number.isFinite(lon) || Math.abs(lat) > 90 || Math.abs(lon) > 180) return null
    if (data.version === 2 && data.source === 'manual') return { version: 2, lat, lon, source: 'manual' }
    if ((data.version === 1 || (data.version === 2 && data.source === 'device')) && typeof timeZone === 'string') {
      return { version: 2, lat, lon, source: 'device', timeZone }
    }
    return null
  } catch {
    return null
  }
}

/** Manual positions stay fixed; device positions count only in their original time zone. */
export function usableLocation(stored: Readonly<StoredLocation> | null): Readonly<StoredLocation> | null {
  return stored && (stored.source === 'manual' || stored.timeZone === currentTimeZone()) ? stored : null
}

function readLocation(): StoredLocation | null {
  try { return parseLocation(localStorage.getItem(LOCATION_STORAGE_KEY)) }
  catch { return null }
}

const stored = ref<StoredLocation | null>(readLocation())
const request = ref<'idle' | 'locating' | 'denied' | 'unavailable'>('idle')
let pending = 0
export const storedLocation = readonly(stored)
export const locationStatus = computed<LocationStatus>(() => {
  if (request.value === 'locating') return 'locating'
  if (stored.value?.source === 'manual') {
    if (request.value === 'denied') return 'manual_denied'
    if (request.value === 'unavailable') return 'manual_unavailable'
    return 'manual'
  }
  if (usableLocation(stored.value)) return 'ready'
  return request.value === 'idle' ? 'missing' : request.value
})

function store(value: StoredLocation | null): void {
  stored.value = value
  try {
    if (value) localStorage.setItem(LOCATION_STORAGE_KEY, JSON.stringify(value))
    else localStorage.removeItem(LOCATION_STORAGE_KEY)
  } catch { /* A position that cannot be saved still works for this visit. */ }
}

/** Saving manually also invalidates any older, still-pending browser request. */
export function setManualLocation(lat: number, lon: number): boolean {
  const value = parseLocation(JSON.stringify({ version: 2, lat, lon, source: 'manual' }))
  if (!value) return false
  pending++
  request.value = 'idle'
  store(value)
  setAppearance({ daylight: 'location' })
  return true
}

/** Failed device updates cannot destroy an explicitly saved manual position. */
export function requestLocation(): void {
  const geolocation = window.isSecureContext && 'geolocation' in navigator ? navigator.geolocation : undefined
  const id = ++pending
  if (!geolocation) {
    if (stored.value?.source !== 'manual') store(null)
    request.value = 'unavailable'
    return
  }
  request.value = 'locating'
  geolocation.getCurrentPosition((position) => {
    if (id !== pending || appearance.value.daylight !== 'location') return
    const value = parseLocation(JSON.stringify({ version: 2, lat: round(position.coords.latitude), lon: round(position.coords.longitude), source: 'device', timeZone: currentTimeZone() }))
    if (!value) {
      if (stored.value?.source !== 'manual') store(null)
      request.value = 'unavailable'
      return
    }
    store(value)
    request.value = 'idle'
  }, (error) => {
    if (id !== pending) return
    if (stored.value?.source !== 'manual') store(null)
    request.value = error.code === error.PERMISSION_DENIED ? 'denied' : 'unavailable'
  }, { enableHighAccuracy: false, maximumAge: 60 * 60 * 1000, timeout: 15_000 })
}

async function refreshIfAllowed(): Promise<void> {
  try {
    const permission = await navigator.permissions?.query({ name: 'geolocation' })
    if (permission?.state === 'granted' && appearance.value.daylight === 'location') requestLocation()
  } catch { /* Without the Permissions API the console waits for the user to ask. */ }
}

export function startLocation(): () => void {
  // Leaving the option forgets a device position; explicit manual choices survive previews.
  const stop = watch(() => appearance.value.daylight, (choice) => {
    if (choice === 'location') return
    pending++
    request.value = 'idle'
    if (stored.value?.source === 'device') store(null)
  }, { immediate: true, flush: 'sync' })
  // After moving to another time zone, refresh only where the browser already
  // allows it; anywhere else the scenery follows local time until the user asks.
  if (appearance.value.daylight === 'location' && !usableLocation(stored.value)) void refreshIfAllowed()
  const onStorage = (event: StorageEvent) => {
    if (event.key === LOCATION_STORAGE_KEY || event.key === null) {
      pending++
      request.value = 'idle'
      stored.value = parseLocation(event.newValue)
    }
  }
  window.addEventListener('storage', onStorage)
  return () => {
    stop()
    window.removeEventListener('storage', onStorage)
  }
}
