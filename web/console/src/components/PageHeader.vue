<script setup lang="ts">
import BurrowScene from './BurrowScene.vue'
defineProps<{ title: string; sub?: string }>()
</script>
<template>
  <header class="page-head">
    <BurrowScene variant="compact" />
    <div class="page-head__content">
      <div class="page-head__text">
        <h1>{{ title }}</h1>
        <p v-if="sub || $slots.sub" class="page-head__sub"><slot name="sub">{{ sub }}</slot></p>
      </div>
      <div v-if="$slots.actions" class="page-head__actions"><slot name="actions" /></div>
    </div>
    <div class="page-head__stage-reserve" aria-hidden="true" />
  </header>
</template>
<style scoped>
.page-head {
  position: relative;
  isolation: isolate;
  display: grid;
  grid-template-columns: minmax(0, 1fr) 13.5rem;
  align-items: center;
  min-height: 10.25rem;
  margin: 1.25rem 0 1.35rem;
  padding: 1.4rem 1.75rem;
  border: 1px solid var(--c-line);
  border-radius: 16px;
  overflow: hidden;
  box-shadow: var(--shadow-1);
}

.page-head__content {
  position: relative;
  z-index: 1;
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  justify-content: center;
  gap: 0.85rem;
  min-width: 0;
}

.page-head__stage-reserve {
  pointer-events: none;
}

.page-head__text {
  min-width: 0;
}

.page-head h1 {
  font-weight: 700;
  letter-spacing: -0.035em;
  font-size: clamp(1.5rem, 2.3vw, 1.85rem);
  color: var(--c-text-loud);
}

.page-head__sub {
  color: var(--c-text-muted);
  margin-top: 0.35rem;
  font-size: 0.85rem;
  overflow-wrap: anywhere;
}

.page-head__actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.7rem;
}

.page-head__actions :deep(button:not(.primary):not(.danger):not(.link)) {
  min-height: 2.25rem;
  padding: 0.35rem 0.9rem;
  font-size: 0.84rem;
  font-weight: 500;
  border-radius: 8px;
  background: color-mix(in srgb, var(--c-surface) 88%, transparent);
  backdrop-filter: blur(8px);
  border-color: color-mix(in srgb, var(--c-line-strong) 45%, var(--c-line));
  box-shadow: var(--shadow-1);
}

.page-head__actions :deep(button:not(.primary):not(.danger):not(.link):hover:not(:disabled)) {
  background: var(--c-surface);
  border-color: var(--c-line-strong);
}

.page-head__actions :deep(button.primary) {
  min-height: 2.25rem;
  padding: 0.35rem 0.95rem;
  font-size: 0.84rem;
  border-radius: 8px;
}

@media (max-width: 63.99rem) {
  .page-head {
    grid-template-columns: minmax(0, 1fr) 10.75rem;
    min-height: 9.25rem;
    padding: 1.25rem 1.35rem;
  }
}

@media (max-width: 44rem) {
  .page-head {
    grid-template-columns: minmax(0, 1fr) 8.25rem;
    min-height: 8.25rem;
    margin: 1rem 0 1.1rem;
    padding: 1.1rem;
  }
  .page-head__actions :deep(button) {
    min-height: 2.45rem;
  }
}
</style>
