import { readonly, ref, watch } from 'vue'

export type DaylightChoice = 'auto' | 'location' | 'dawn' | 'day' | 'dusk' | 'night'
export interface AppearancePreferences {
  version: 1
  daylight: DaylightChoice
  motion: boolean
}

export const APPEARANCE_STORAGE_KEY = 'qalum.console.appearance'
const DEFAULTS: AppearancePreferences = { version: 1, daylight: 'auto', motion: true }
const DAYLIGHTS: readonly string[] = ['auto', 'location', 'dawn', 'day', 'dusk', 'night']

// Keep this contract in sync with the blocking public/appearance-init.js.
export function parseAppearance(value: string | null): AppearancePreferences {
  try {
    const saved: unknown = value ? JSON.parse(value) : null
    if (!saved || typeof saved !== 'object' || !('version' in saved) || saved.version !== 1) return { ...DEFAULTS }
    const data = saved as Record<string, unknown>
    return {
      version: 1,
      daylight: typeof data.daylight === 'string' && DAYLIGHTS.includes(data.daylight) ? data.daylight as DaylightChoice : DEFAULTS.daylight,
      motion: typeof data.motion === 'boolean' ? data.motion : DEFAULTS.motion,
    }
  } catch {
    return { ...DEFAULTS }
  }
}

function readAppearance(): AppearancePreferences {
  try { return parseAppearance(localStorage.getItem(APPEARANCE_STORAGE_KEY)) }
  catch { return { ...DEFAULTS } }
}

const state = ref<AppearancePreferences>(readAppearance())
export const appearance = readonly(state)
export const systemReducedMotion = ref(false)

/** Changes never remount the application or depend on persistent storage. */
export function setAppearance(patch: Partial<Omit<AppearancePreferences, 'version'>>): void {
  state.value = parseAppearance(JSON.stringify({ ...state.value, ...patch, version: 1 }))
  try { localStorage.setItem(APPEARANCE_STORAGE_KEY, JSON.stringify(state.value)) }
  catch { /* A preference that cannot be saved still works for this visit. */ }
}

/** Apply motion preference; daylight.ts owns the clock, resolved phase, and canvas palette. */
export function startAppearance(): () => void {
  const media = window.matchMedia('(prefers-reduced-motion: reduce)')
  const syncMotion = () => { systemReducedMotion.value = media.matches }
  syncMotion()
  media.addEventListener('change', syncMotion)
  const stop = watch([state, systemReducedMotion], () => {
    const root = document.documentElement
    root.dataset.motion = state.value.motion && !systemReducedMotion.value ? 'full' : 'reduced'
  }, { immediate: true, flush: 'sync' })
  const onStorage = (event: StorageEvent) => {
    if (event.key === APPEARANCE_STORAGE_KEY || event.key === null) state.value = parseAppearance(event.newValue)
  }
  window.addEventListener('storage', onStorage)
  return () => {
    stop()
    media.removeEventListener('change', syncMotion)
    window.removeEventListener('storage', onStorage)
  }
}
