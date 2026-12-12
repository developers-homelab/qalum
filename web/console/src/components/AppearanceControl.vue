<script setup lang="ts">
import { computed, nextTick, onUnmounted, ref, useId, watch } from 'vue'
import { previewDaylight } from '../daylight'
import { appearance, setAppearance, systemReducedMotion, type DaylightChoice } from '../appearance'
import { locationStatus, requestLocation, storedLocation, usableLocation, setManualLocation } from '../location'
import { t } from '../i18n'
import { trapDialogTab } from '../dialogFocus'
import { browserTimeZone, fixedOffsetTimeZone, inferredTimeZone } from '../timezone'

const daylights = ['auto', 'location'] as const
const fixedPeriods = ['dawn', 'day', 'dusk', 'night'] as const
type FixedPeriod = typeof fixedPeriods[number]
const isFixedPeriod = (value: DaylightChoice): value is FixedPeriod => (fixedPeriods as readonly string[]).includes(value)
const fixedSelected = computed(() => isFixedPeriod(appearance.value.daylight))
const fixedPeriod = ref<FixedPeriod>(isFixedPeriod(appearance.value.daylight) ? appearance.value.daylight : 'day')
const fixedOpen = ref(false)
const fixedControl = ref<HTMLDivElement | null>(null)
const fixedTrigger = ref<HTMLButtonElement | null>(null)
const fixedOptions = ref<HTMLButtonElement[]>([])
const trigger = ref<HTMLButtonElement | null>(null)
const dialog = ref<HTMLDialogElement | null>(null)
const titleId = useId()
const descriptionId = useId()
const motionHintId = useId()
const latitude = ref<string | number>('')
const longitude = ref<string | number>('')
const coordinateError = ref(false)
let backdropPressed = false
const previewOpen = ref(false), previewTime = ref(810), playing = ref(false)
let previewTimer: number | undefined
const previewClock = computed(() => `${String(Math.floor(previewTime.value / 60)).padStart(2,'0')}:${String(previewTime.value % 60).padStart(2,'0')}`)
function stopPreview() { window.clearInterval(previewTimer); playing.value = false }
function resetPreview() { stopPreview(); previewOpen.value = false; previewDaylight(null) }
function togglePreview() {
  if (playing.value) { stopPreview(); return }
  playing.value = true
  previewTimer = window.setInterval(() => { previewTime.value = (previewTime.value + 4) % 1440; previewDaylight(previewTime.value) }, 90)
}
function previewToggle(event: Event) {
  previewOpen.value = (event.target as HTMLDetailsElement).open
  if (previewOpen.value) previewDaylight(previewTime.value)
  else { stopPreview(); previewDaylight(null) }
}
onUnmounted(resetPreview)

watch(() => appearance.value.daylight, value => {
  if (isFixedPeriod(value)) fixedPeriod.value = value
  else fixedOpen.value = false
})

function open() {
  latitude.value = storedLocation.value ? String(storedLocation.value.lat) : ''
  longitude.value = storedLocation.value ? String(storedLocation.value.lon) : ''
  coordinateError.value = false
  fixedOpen.value = false
  if (dialog.value && !dialog.value.open) dialog.value.showModal()
}

function restoreFocus() {
  resetPreview()
  fixedOpen.value = false
  // Native close already restores focus synchronously. Its queued close event
  // must not pull focus back after the user has Tabbed into the next field.
  if (document.activeElement === document.body || dialog.value?.contains(document.activeElement)) {
    trigger.value?.focus({ preventScroll: true })
  }
}

function outsideDialog(event: MouseEvent): boolean {
  if (!dialog.value || event.target !== dialog.value) return false
  const bounds = dialog.value.getBoundingClientRect()
  return event.clientX < bounds.left || event.clientX > bounds.right || event.clientY < bounds.top || event.clientY > bounds.bottom
}

function dismissBackdrop(event: MouseEvent) {
  if (backdropPressed && outsideDialog(event)) dialog.value?.close()
  backdropPressed = false
}

function dialogPointerDown(event: PointerEvent) {
  backdropPressed = outsideDialog(event)
  if (!fixedControl.value?.contains(event.target as Node)) fixedOpen.value = false
}

// The position is requested only from this choice or its button, never on load.
function chooseDaylight(daylight: DaylightChoice) {
  resetPreview()
  fixedOpen.value = false
  setAppearance({ daylight })
  if (daylight === 'location' && !usableLocation(storedLocation.value)) requestLocation()
}

async function openFixed() {
  fixedOpen.value = true
  await nextTick()
  if (fixedOpen.value) fixedOptions.value.find(option => option.value === fixedPeriod.value)?.focus()
}

function chooseFixed() {
  setAppearance({ daylight: fixedPeriod.value })
  void openFixed()
}

function closeFixed(restore = false) {
  fixedOpen.value = false
  if (restore) fixedTrigger.value?.focus()
}

function selectPeriod(period: FixedPeriod) {
  resetPreview()
  fixedPeriod.value = period
  setAppearance({ daylight: period })
  closeFixed(true)
}

function fixedKeydown(event: KeyboardEvent) {
  const key = event.key
  if (fixedOpen.value && key === 'Escape') {
    event.preventDefault(); event.stopPropagation(); closeFixed(true)
  } else if (fixedOpen.value && key === 'Tab') {
    // Let native Tab continue from the trigger after removing the popup.
    closeFixed(true)
  } else if (key === 'ArrowDown' || key === 'ArrowUp' || (fixedOpen.value && (key === 'Home' || key === 'End'))) {
    event.preventDefault()
    if (!fixedOpen.value) { void openFixed(); return }
    const options = fixedOptions.value, index = options.indexOf(document.activeElement as HTMLButtonElement)
    const next = key === 'Home' ? 0 : key === 'End' ? options.length - 1
      : (index + (key === 'ArrowDown' ? 1 : -1) + options.length) % options.length
    options[next]?.focus()
  }
}

function fixedFocusout(event: FocusEvent) {
  if (!fixedControl.value?.contains(event.relatedTarget as Node | null)) fixedOpen.value = false
}

function saveCoordinates() {
  coordinateError.value = !String(latitude.value).trim() || !String(longitude.value).trim() ||
    !setManualLocation(Number(latitude.value), Number(longitude.value))
}
</script>

<template>
  <button ref="trigger" type="button" class="appearance-trigger" data-testid="appearance-trigger" aria-haspopup="dialog" @click="open">
    <svg viewBox="0 0 24 24" width="18" height="18" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.6">
      <circle cx="12" cy="12" r="7.5" />
      <path d="M12 4.5a7.5 7.5 0 0 0 0 15Z" fill="currentColor" stroke="none" />
      <path d="M12 1v2M12 21v2M1 12h2M21 12h2" />
    </svg>
    <span>{{ t('appearance_title') }}</span>
  </button>

  <dialog ref="dialog" class="appearance-dialog" data-testid="appearance-dialog" :aria-labelledby="titleId" :aria-describedby="descriptionId" @close="restoreFocus" @keydown.stop="trapDialogTab" @pointerdown="dialogPointerDown" @click="dismissBackdrop">
    <div class="appearance-dialog__body">
      <header class="appearance-dialog__header">
        <h2 :id="titleId">{{ t('appearance_title') }}</h2>
        <button type="button" class="appearance-dialog__close" data-testid="appearance-close" :aria-label="t('appearance_close')" autofocus @click="dialog?.close()">
          <svg viewBox="0 0 24 24" width="20" height="20" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.6"><path d="m6 6 12 12M18 6 6 18" /></svg>
        </button>
      </header>
      <p :id="descriptionId" class="appearance-dialog__description">{{ t('appearance_description') }}</p>

      <fieldset class="appearance-fieldset" data-testid="appearance-light-settings">
        <legend>{{ t('appearance_daylight') }}</legend>
        <div class="appearance-daylights">
          <label v-for="daylight in daylights" :key="daylight" class="appearance-daylight" :class="{ 'is-selected': appearance.daylight === daylight }">
            <input type="radio" :name="`${titleId}-daylight`" :value="daylight" :checked="appearance.daylight === daylight" @change="chooseDaylight(daylight)" />
            <span>{{ t(`appearance_daylight_${daylight}`) }}</span>
          </label>
          <label class="appearance-daylight" :class="{ 'is-selected': fixedSelected }">
            <input type="radio" :name="`${titleId}-daylight`" value="fixed" :checked="fixedSelected" data-testid="appearance-fixed-radio" @change="chooseFixed" @click="fixedSelected && openFixed()" />
            <span :id="`${titleId}-fixed-label`">{{ t('appearance_daylight_fixed') }}</span>
          </label>
        </div>
        <div v-if="fixedSelected" ref="fixedControl" class="appearance-fixed" @keydown="fixedKeydown" @focusout="fixedFocusout">
          <button ref="fixedTrigger" type="button" class="appearance-fixed__trigger" data-testid="appearance-fixed-trigger" aria-haspopup="listbox" :aria-expanded="fixedOpen" :aria-controls="`${titleId}-fixed-options`" :aria-labelledby="`${titleId}-fixed-label ${titleId}-fixed-value`" @click="fixedOpen ? closeFixed() : openFixed()">
            <span :id="`${titleId}-fixed-value`">{{ t(`appearance_daylight_${fixedPeriod}`) }}</span>
            <svg viewBox="0 0 20 20" width="18" height="18" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.6" :class="{ 'is-open': fixedOpen }"><path d="m5 7.5 5 5 5-5" /></svg>
          </button>
          <div v-if="fixedOpen" :id="`${titleId}-fixed-options`" role="listbox" class="appearance-fixed__options" :aria-labelledby="`${titleId}-fixed-label`" data-testid="appearance-fixed-options">
            <button v-for="period in fixedPeriods" :key="period" ref="fixedOptions" type="button" role="option" tabindex="-1" :value="period" :aria-selected="appearance.daylight === period" class="appearance-daylight appearance-fixed__option" :class="{ 'is-selected': appearance.daylight === period }" :data-testid="`appearance-period-${period}`" @click="selectPeriod(period)">
              <span class="appearance-fixed__swatch" :class="`appearance-fixed__swatch--${period}`" aria-hidden="true"></span>
              <span>{{ t(`appearance_daylight_${period}`) }}</span>
            </button>
          </div>
        </div>
        <template v-if="appearance.daylight === 'location'">
          <div class="appearance-location">
            <p class="appearance-dialog__hint" role="status" data-testid="appearance-location-status">{{ t(`appearance_location_${locationStatus}`) }}</p>
            <button type="button" data-testid="appearance-location-update" @click="requestLocation">{{ t('appearance_location_update') }}</button>
          </div>
          <form class="appearance-coordinates" @submit.prevent="saveCoordinates" novalidate>
            <label>{{ t('appearance_latitude') }}
              <input v-model="latitude" type="number" inputmode="decimal" min="-90" max="90" step="any" data-testid="appearance-latitude" :aria-invalid="coordinateError" :aria-describedby="`${titleId}-coordinates-hint`" />
            </label>
            <label>{{ t('appearance_longitude') }}
              <input v-model="longitude" type="number" inputmode="decimal" min="-180" max="180" step="any" data-testid="appearance-longitude" :aria-invalid="coordinateError" :aria-describedby="`${titleId}-coordinates-hint`" />
            </label>
            <button type="submit" data-testid="appearance-coordinates-save">{{ t('appearance_coordinates_save') }}</button>
            <p :id="`${titleId}-coordinates-hint`" class="appearance-dialog__hint" :role="coordinateError ? 'alert' : undefined">{{ t(coordinateError ? 'appearance_coordinates_error' : 'appearance_coordinates_hint') }}</p>
          </form>
        </template>
        <template v-else>
          <p class="appearance-dialog__hint"><template v-if="appearance.daylight === 'auto'">{{ t('appearance_timezone_hint') }} {{ inferredTimeZone ?? browserTimeZone }}</template><template v-else>{{ t('appearance_auto_hint') }}</template></p>
          <p v-if="appearance.daylight === 'auto' && fixedOffsetTimeZone" class="appearance-dialog__hint" data-testid="appearance-timezone-fixed">{{ inferredTimeZone ? t('appearance_timezone_inferred_hint', { zone: browserTimeZone }) : t('appearance_timezone_fixed_hint') }}</p>
        </template>
      </fieldset>

      <div class="appearance-motion">
        <label class="appearance-motion__label">
          <input type="checkbox" data-testid="appearance-motion" :checked="appearance.motion" :aria-describedby="motionHintId" @change="setAppearance({ motion: ($event.target as HTMLInputElement).checked })" />
          <span>{{ t('appearance_motion') }}</span>
        </label>
        <p :id="motionHintId" class="appearance-dialog__hint">{{ t(systemReducedMotion ? 'appearance_motion_reduced' : 'appearance_motion_hint') }}</p>
      </div>

      <details class="appearance-preview" :open="previewOpen" @toggle="previewToggle">
        <summary>{{ t('uiDayPreview') }}</summary>
        <div class="appearance-preview__tools"><output>{{ previewClock }}</output><button type="button" :aria-label="t(playing ? 'uiPreviewPause' : 'uiPreviewPlay')" :aria-pressed="playing" @click="togglePreview">{{ t(playing ? 'uiPreviewPause' : 'uiPreviewPlay') }}</button></div>
        <input v-model.number="previewTime" type="range" min="0" max="1439" step="1" :aria-label="t('uiPreviewTime')" :aria-valuetext="previewClock" @input="stopPreview(); previewDaylight(previewTime)" />
      </details>
      <footer class="appearance-dialog__footer">
        <button type="button" class="primary" @click="dialog?.close()">{{ t('appearance_done') }}</button>
      </footer>
    </div>
  </dialog>
</template>

<style scoped>
.appearance-trigger { display: inline-flex; align-items: center; justify-content: center; gap: .5rem; white-space: nowrap; min-height: 44px; }
.appearance-trigger svg { flex-shrink: 0; }
.appearance-dialog { width: min(34rem, calc(100vw - 2rem)); max-height: calc(100dvh - 2rem); padding: 0; margin: auto; overflow-y: auto; border: 1px solid var(--c-line); border-radius: 1.25rem; background: var(--c-surface); color: var(--c-text); box-shadow: var(--shadow-3); }
.appearance-dialog::backdrop { background: var(--c-scrim); }
.appearance-dialog__body { display: grid; gap: 1.5rem; padding: 1.5rem; }
.appearance-dialog__header { display: flex; align-items: center; justify-content: space-between; gap: 1rem; }
.appearance-dialog__header h2 { margin: 0; font-size: 1.35rem; font-weight: 650; }
.appearance-dialog__close { display: grid; place-items: center; width: 44px; height: 44px; padding: 0; flex-shrink: 0; }
.appearance-dialog__description { margin: -1rem 0 0; color: var(--c-text-muted); font-size: .9rem; line-height: 1.6; }
.appearance-fieldset { min-inline-size: 0; margin: 0; border: 0; padding: 0; }
.appearance-fieldset legend { padding: 0; margin-bottom: .75rem; color: var(--c-text); font-size: .9rem; font-weight: 650; }
.appearance-daylight.is-selected { border-color: var(--c-accent); outline: 1px solid var(--c-accent); }
.appearance-daylight:focus-within { outline: 3px solid var(--c-focus); outline-offset: 3px; }
.appearance-daylight input, .appearance-motion input { width: 1rem; height: 1rem; min-height: 0; margin: .1rem 0 0; padding: 0; flex-shrink: 0; accent-color: var(--c-accent); }
.appearance-daylights { display: flex; flex-wrap: wrap; gap: .5rem; }
.appearance-daylight { display: inline-flex; align-items: center; gap: .45rem; min-height: 44px; padding: .55rem .75rem; border: 1px solid var(--c-line); border-radius: .65rem; background: var(--c-surface-raised); font-size: .85rem; cursor: pointer; }
.appearance-fixed { position: relative; margin-top: .75rem; }
.appearance-fixed__trigger { width: 100%; justify-content: space-between; padding: .55rem .75rem; border-radius: .65rem; font-size: .85rem; }
.appearance-fixed__trigger svg.is-open { transform: rotate(180deg); }
.appearance-fixed__options { margin-top: .5rem; display: grid; gap: .45rem; padding: .55rem; border: 1px solid var(--c-line-strong); border-radius: .8rem; background: var(--c-surface); box-shadow: var(--shadow-1); }
.appearance-fixed__option { width: 100%; justify-content: flex-start; }
.appearance-fixed__swatch { width: 1.15rem; height: 1.15rem; flex-shrink: 0; border-radius: 50%; border: 1px solid var(--c-line-strong); }
.appearance-fixed__swatch--dawn { background: linear-gradient(135deg, #f6c9a4, #8eb2d2); }
.appearance-fixed__swatch--day { background: linear-gradient(135deg, #79b8e8, #e9f4fc); }
.appearance-fixed__swatch--dusk { background: linear-gradient(135deg, #f2be96, #32294a); }
.appearance-fixed__swatch--night { background: linear-gradient(135deg, #8eb7d6, #13233b); }
.appearance-dialog__hint { margin: .6rem 0 0; font-size: .82rem; line-height: 1.6; color: var(--c-text-muted); }
.appearance-location { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: .6rem 1rem; }
.appearance-location .appearance-dialog__hint { flex: 1 1 16rem; }
.appearance-location button { margin-top: .6rem; }
.appearance-coordinates { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: .65rem; margin-top: 1rem; }
.appearance-coordinates label { display: grid; gap: .4rem; font-size: .85rem; font-weight: 550; }
.appearance-coordinates input { width: 100%; min-width: 0; }
.appearance-coordinates button, .appearance-coordinates p { grid-column: 1 / -1; }
.appearance-coordinates p { margin: 0; font-weight: 400; }
.appearance-motion { padding-top: 1.25rem; border-top: 1px solid var(--c-line); }
.appearance-motion__label { display: inline-flex; align-items: center; gap: .6rem; min-height: 44px; color: var(--c-text); cursor: pointer; font-weight: 550; }
.appearance-motion .appearance-dialog__hint { margin-top: 0; }
.appearance-dialog__footer { display: flex; justify-content: flex-end; }
@media (max-width: 420px) {
  .appearance-dialog__body { gap: 1.25rem; padding: 1.1rem; }
}
</style>
