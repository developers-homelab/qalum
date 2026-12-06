<script setup lang="ts">
// InfoNote is a standing explanation on a page: what a rule is, not what just
// happened (that is Notice). It is not announced, because it does not change.
import AppIcon from './AppIcon.vue'
defineProps<{ title?: string; icon?: string; tone?: 'info' | 'quiet' }>()
</script>
<template>
  <div class="info-note" :class="`info-note--${tone ?? 'info'}`">
    <AppIcon :name="icon ?? 'info'" :size="18" />
    <div class="info-note__body">
      <strong v-if="title" class="info-note__title">{{ title }}</strong>
      <span class="info-note__text"><slot /></span>
    </div>
  </div>
</template>
<style scoped>
.info-note {
  display: flex;
  gap: var(--space-2);
  align-items: flex-start;
  padding: var(--space-3);
  border-radius: var(--radius-2);
  font-size: var(--text-sm);
  color: var(--c-text);
}
.info-note--info { background: color-mix(in srgb, var(--c-accent) 9%, var(--c-surface)); }
.info-note--quiet { background: var(--c-surface-sunken); color: var(--c-text-muted); }
.info-note :deep(.app-icon) { color: var(--c-accent); margin-top: .1rem; }
.info-note__body { display: grid; gap: var(--space-1); min-width: 0; }
.info-note__title { font-weight: 600; }
.info-note__text { overflow-wrap: anywhere; }
</style>
