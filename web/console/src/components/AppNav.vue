<script setup lang="ts">
import { nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import NavContent from './NavContent.vue'
import { t } from '../i18n'
import { trapDialogTab } from '../dialogFocus'
const props = defineProps<{ open: boolean }>()
const emit = defineEmits<{ dismiss: []; signOut: [] }>()
const media = window.matchMedia('(min-width: 64rem)')
const wide = ref(media.matches)
const drawer = ref<HTMLDialogElement | null>(null)
const updateWidth = () => { wide.value = media.matches; if (wide.value) emit('dismiss') }
onMounted(() => media.addEventListener('change', updateWidth))
onUnmounted(() => media.removeEventListener('change', updateWidth))
watch([() => props.open, wide], async () => {
  await nextTick()
  if (!drawer.value) return
  if (props.open && !wide.value && !drawer.value.open) drawer.value.showModal()
  else if (!props.open && drawer.value.open) drawer.value.close()
}, { immediate: true })
function backdrop(event: MouseEvent) {
  const el = drawer.value
  if (!el || event.target !== el) return
  const box = el.getBoundingClientRect()
  if (event.clientX > box.right || event.clientY > box.bottom || event.clientX < box.left || event.clientY < box.top) emit('dismiss')
}
</script>
<template>
  <aside v-if="wide" class="nav-dock"><NavContent @dismiss="emit('dismiss')" @sign-out="emit('signOut')" /></aside>
  <dialog v-else ref="drawer" class="nav-drawer" :aria-label="t('navPrimary')" @cancel.prevent="emit('dismiss')" @close="emit('dismiss')" @click="backdrop" @keydown="trapDialogTab">
    <NavContent closable @dismiss="emit('dismiss')" @sign-out="emit('signOut')" />
  </dialog>
</template>
<style scoped>
.nav-dock { position: fixed; inset: 0 auto 0 0; width: 15rem; overflow-y: auto; background: var(--c-nav); border-right: 1px solid var(--c-line); z-index: var(--z-header); }
.nav-drawer { position: fixed; inset: 0 auto 0 0; width: min(19rem, calc(100vw - 3rem)); height: 100dvh; max-height: none; margin: 0; padding: 0; border: 0; background: var(--c-nav); color: var(--c-text); }
.nav-drawer::backdrop { background: var(--c-scrim); }
</style>
