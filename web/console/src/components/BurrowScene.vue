<script setup lang="ts">
import { computed } from 'vue'
import { phase } from '../daylight'
import HabitatPanorama from './HabitatPanorama.vue'

const props = withDefaults(defineProps<{ variant?: 'login' | 'overview' | 'compact' }>(), { variant: 'compact' })

const isLogin = computed(() => props.variant === 'login')
const stageViewBox = computed(() => (isLogin.value ? '0 0 986 1120' : '0 0 986 900'))
const backdropSrc = computed(() => `/console/burrow/${phase.value}-backdrop.webp`)
const pangolinSrc = computed(() => `/console/burrow/${phase.value}-pangolin.webp`)

const dawnCy = computed(() => (isLogin.value ? 585 : 365))
const dayCy = computed(() => (isLogin.value ? 225 : 152))
const duskCy = computed(() => (isLogin.value ? 605 : 385))
const moonCy = computed(() => (isLogin.value ? 225 : 148))
const moonPath = computed(() =>
  isLogin.value
    ? 'M640.0 246.8 A50.0 50.0 0 1 1 598.6 175.1 A41.5 41.5 0 1 0 640.0 246.8 Z'
    : 'M640.0 169.8 A50.0 50.0 0 1 1 598.6 98.1 A41.5 41.5 0 1 0 640.0 169.8 Z',
)

const ambientStars = [
  { left: '6%', top: '16%', size: 2, group: 'a' },
  { left: '14%', top: '36%', size: 1.5, group: 'b' },
  { left: '22%', top: '13%', size: 2, group: 'c' },
  { left: '32%', top: '28%', size: 1.5, group: 'a' },
  { left: '43%', top: '17%', size: 2, group: 'b' },
  { left: '52%', top: '34%', size: 1.5, group: 'c' },
  { left: '64%', top: '15%', size: 2, group: 'a' },
  { left: '74%', top: '27%', size: 1.5, group: 'b' },
  { left: '84%', top: '13%', size: 2, group: 'c' },
  { left: '93%', top: '24%', size: 1.5, group: 'a' },
] as const
</script>

<template>
  <div class="burrow-scene" :class="[`burrow-scene--${variant}`, `burrow-scene--${phase}`]" data-testid="burrow-scene" aria-hidden="true">
    <HabitatPanorama v-if="!isLogin" />
    <template v-else>
    <div class="burrow-sky">
      <div v-if="phase === 'night'" class="burrow-sky-stars">
        <span
          v-for="(star, idx) in ambientStars"
          :key="idx"
          class="burrow-sky-star"
          :class="`burrow-star--${star.group}`"
          :style="{ left: star.left, top: star.top, width: `${star.size}px`, height: `${star.size}px` }"
        />
      </div>
    </div>
    <div v-if="!isLogin" class="burrow-horizon" />

    <div class="burrow-stage">
      <!-- Celestial body anchored inside the burrow stage so its proportion and
           spatial relationship to the burrow & pangolin stay faithful to
           qalum-concept-draft-v1.jpg at every viewport and banner size. -->
      <svg class="burrow-stage__celestial" :viewBox="stageViewBox" preserveAspectRatio="xMidYMid meet" focusable="false">
        <defs>
          <radialGradient id="qalum-dawn-halo" cx="50%" cy="50%" r="50%">
            <stop offset="0%" stop-color="#fff5da" stop-opacity="0.92" />
            <stop offset="38%" stop-color="#ffd594" stop-opacity="0.46" />
            <stop offset="100%" stop-color="#ffd594" stop-opacity="0" />
          </radialGradient>
          <radialGradient id="qalum-day-halo" cx="50%" cy="50%" r="50%">
            <stop offset="0%" stop-color="#fff6cf" stop-opacity="0.82" />
            <stop offset="45%" stop-color="#ffe79e" stop-opacity="0.32" />
            <stop offset="100%" stop-color="#ffe79e" stop-opacity="0" />
          </radialGradient>
          <radialGradient id="qalum-dusk-halo" cx="50%" cy="50%" r="50%">
            <stop offset="0%" stop-color="#ffe4b8" stop-opacity="0.94" />
            <stop offset="42%" stop-color="#f29b72" stop-opacity="0.48" />
            <stop offset="100%" stop-color="#f29b72" stop-opacity="0" />
          </radialGradient>
          <radialGradient id="qalum-moon-halo" cx="50%" cy="50%" r="50%">
            <stop offset="0%" stop-color="#e8f1ff" stop-opacity="0.34" />
            <stop offset="48%" stop-color="#8eb7d6" stop-opacity="0.10" />
            <stop offset="100%" stop-color="#8eb7d6" stop-opacity="0" />
          </radialGradient>
        </defs>

        <g v-if="phase === 'dawn'" class="burrow-celestial__orb">
          <circle cx="555" :cy="dawnCy" r="220" fill="url(#qalum-dawn-halo)" />
          <circle cx="555" :cy="dawnCy" r="56" fill="#fff4d6" />
        </g>

        <g v-else-if="phase === 'day'" class="burrow-celestial__orb">
          <circle cx="555" :cy="dayCy" r="145" fill="url(#qalum-day-halo)" />
          <circle cx="555" :cy="dayCy" r="46" fill="#fff2c6" />
        </g>

        <g v-else-if="phase === 'dusk'" class="burrow-celestial__orb">
          <circle cx="555" :cy="duskCy" r="235" fill="url(#qalum-dusk-halo)" />
          <circle cx="555" :cy="duskCy" r="62" fill="#ffe0ad" />
        </g>

        <g v-else class="burrow-celestial__night">
          <circle cx="595" :cy="moonCy" r="148" fill="url(#qalum-moon-halo)" />
          <path :d="moonPath" fill="#f8f1d6" />
          <g fill="#dcecff">
            <circle class="burrow-star burrow-star--a" cx="440" :cy="moonCy - 34" r="4.5" />
            <circle class="burrow-star burrow-star--b" cx="736" :cy="moonCy - 38" r="4" />
            <circle class="burrow-star burrow-star--c" cx="492" :cy="moonCy + 64" r="3.5" />
            <circle class="burrow-star burrow-star--a" cx="852" :cy="moonCy + 18" r="3.5" />
          </g>
        </g>
      </svg>

      <div class="burrow-art">
        <img class="burrow-art__layer burrow-art__backdrop" :src="backdropSrc" alt="" decoding="sync" />
        <img class="burrow-art__layer burrow-art__pangolin" :src="pangolinSrc" alt="" decoding="sync" />
        <svg v-if="phase === 'day'" class="burrow-art__zzz" viewBox="0 0 60 44" focusable="false">
          <text class="zzz-glyph zzz-glyph--1" x="10" y="34">z</text>
          <text class="zzz-glyph zzz-glyph--2" x="24" y="23">Z</text>
          <text class="zzz-glyph zzz-glyph--3" x="40" y="13">Z</text>
        </svg>
        <svg v-else-if="phase === 'dusk'" class="burrow-art__wake" viewBox="0 0 56 40" focusable="false">
          <line class="wake-ray wake-ray--1" x1="16" y1="30" x2="10" y2="14" />
          <line class="wake-ray wake-ray--2" x1="28" y1="26" x2="31" y2="9" />
          <line class="wake-ray wake-ray--3" x1="38" y1="32" x2="50" y2="21" />
        </svg>
      </div>
    </div>
    </template>
  </div>
</template>

<style scoped>
.burrow-scene {
  position: absolute;
  inset: 0;
  overflow: hidden;
  pointer-events: none;
  isolation: isolate;
  background: var(--c-hero);
}

.burrow-sky {
  position: absolute;
  inset: 0;
  background: linear-gradient(180deg, var(--day-sky-top) 0%, var(--day-sky-mid) 58%, var(--day-sky-low) 100%);
  opacity: 0.48;
}

.burrow-scene--night .burrow-sky {
  opacity: 0.76;
}

.burrow-scene--dusk .burrow-sky {
  opacity: 0.64;
}

.burrow-scene--login {
  background: linear-gradient(180deg, var(--day-sky-top) 0%, var(--day-sky-mid) 54%, var(--c-ground) 100%);
}

.burrow-scene--login .burrow-sky {
  opacity: 0.88;
}

.burrow-sky-stars {
  position: absolute;
  inset: 0 0 34% 0;
}

.burrow-sky-star {
  position: absolute;
  border-radius: 50%;
  background: #dcecff;
  opacity: 0.65;
}

.burrow-horizon {
  position: absolute;
  left: 0;
  right: 0;
  bottom: 0;
  height: 17%;
  background: linear-gradient(180deg, transparent 0%, color-mix(in srgb, var(--c-text-loud) 10%, transparent) 100%);
  opacity: 0.55;
}

.burrow-scene--night .burrow-horizon,
.burrow-scene--dusk .burrow-horizon {
  background: linear-gradient(180deg, transparent 0%, rgb(6 12 24 / 0.28) 100%);
  opacity: 0.88;
}

.burrow-stage {
  position: absolute;
  aspect-ratio: 986 / 900;
}

.burrow-scene--login .burrow-stage {
  aspect-ratio: 986 / 1120;
  width: min(46vw, 36rem, 74dvh);
  left: 4%;
  bottom: 6%;
  top: auto;
}

.burrow-stage__celestial {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  overflow: visible;
}

.burrow-art {
  position: absolute;
  left: 0;
  right: 0;
  bottom: 0;
  aspect-ratio: 986 / 725;
}

.burrow-art__layer {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  object-fit: contain;
  user-select: none;
  -webkit-user-drag: none;
}

.burrow-art__zzz {
  position: absolute;
  left: 60%;
  top: 38%;
  width: 12%;
  height: auto;
  overflow: visible;
  pointer-events: none;
}

.burrow-art__wake {
  position: absolute;
  left: 67%;
  top: 41%;
  width: 10%;
  height: auto;
  overflow: visible;
  pointer-events: none;
}

.wake-ray {
  stroke: #fff3da;
  stroke-width: 4;
  stroke-linecap: round;
  opacity: 0.92;
}

.zzz-glyph {
  fill: #fff6e0;
  stroke: rgb(42 28 18 / 0.42);
  stroke-width: 1.8;
  paint-order: stroke;
  font-family: var(--font-sans);
  font-weight: 700;
  opacity: 0.92;
}

.zzz-glyph--1 { font-size: 11px; }
.zzz-glyph--2 { font-size: 14px; }
.zzz-glyph--3 { font-size: 17px; }

.burrow-scene--login .burrow-art::before {
  content: '';
  position: absolute;
  left: 6%;
  right: 6%;
  bottom: -4%;
  height: 16%;
  background: radial-gradient(ellipse at center, rgb(12 24 38 / 0.24) 0%, transparent 72%);
  pointer-events: none;
}

/* Unified panoramic hero stage for both Overview and PageHeader cards */
.burrow-scene--overview,
.burrow-scene--compact {
  container-type: size;
}

.burrow-scene--overview .burrow-stage,
.burrow-scene--compact .burrow-stage {
  height: min(100cqh - 0.35rem, 10rem);
  width: auto;
  right: 1.5rem;
  bottom: 0.15rem;
}

/* Motion only runs when explicitly enabled and tab is visible */
:root[data-motion="full"][data-visibility="visible"] .burrow-art__pangolin {
  animation: qalum-breathe 5.8s ease-in-out infinite;
}

:root[data-motion="full"][data-visibility="visible"] .burrow-scene--day .burrow-art__pangolin {
  animation: qalum-sleep-breathe 7.2s ease-in-out infinite;
}

:root[data-motion="full"][data-visibility="visible"] .burrow-celestial__orb {
  transform-box: fill-box;
  transform-origin: center;
  animation: qalum-celestial-glow 8s ease-in-out infinite;
}

:root[data-motion="full"][data-visibility="visible"] .zzz-glyph--1 {
  animation: qalum-zzz 3.6s ease-out infinite;
}

:root[data-motion="full"][data-visibility="visible"] .zzz-glyph--2 {
  animation: qalum-zzz 3.6s ease-out 1.1s infinite;
}

:root[data-motion="full"][data-visibility="visible"] .zzz-glyph--3 {
  animation: qalum-zzz 3.6s ease-out 2.2s infinite;
}

:root[data-motion="full"][data-visibility="visible"] .wake-ray {
  animation: qalum-twinkle 2.8s ease-in-out infinite;
}

:root[data-motion="full"][data-visibility="visible"] .burrow-star--a {
  animation: qalum-twinkle 4.2s ease-in-out infinite;
}

:root[data-motion="full"][data-visibility="visible"] .burrow-star--b {
  animation: qalum-twinkle 5.5s ease-in-out 1.4s infinite;
}

:root[data-motion="full"][data-visibility="visible"] .burrow-star--c {
  animation: qalum-twinkle 6.4s ease-in-out 2.6s infinite;
}

@media (prefers-reduced-motion: reduce) {
  .burrow-art__pangolin,
  .burrow-celestial__orb,
  .zzz-glyph,
  .wake-ray,
  .burrow-star,
  .burrow-sky-star {
    animation: none !important;
  }
}

@media (max-width: 63.99rem) {
  .burrow-scene--overview .burrow-stage,
  .burrow-scene--compact .burrow-stage {
    height: min(100cqh - 0.35rem, 8.6rem);
    right: 1rem;
  }
}

@media (max-width: 44rem) {
  .burrow-scene--login .burrow-stage {
    width: min(68vw, 16rem);
    left: 50%;
    top: auto;
    bottom: 1.4rem;
    transform: translateX(-50%);
  }
  .burrow-scene--overview .burrow-stage,
  .burrow-scene--compact .burrow-stage {
    height: min(100cqh - 0.35rem, 6.8rem);
    right: 0.65rem;
  }
}
</style>
