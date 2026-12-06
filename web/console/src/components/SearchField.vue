<script setup lang="ts">
// SearchField is a labelled search box. The placeholder says what it finds;
// the label, read by assistive technology, says the same.
import AppIcon from './AppIcon.vue'
defineProps<{ label: string }>()
const model = defineModel<string>({ default: '' })
</script>
<template>
  <label class="search-field">
    <span class="sr-only">{{ label }}</span>
    <AppIcon name="search" :size="16" />
    <input v-model="model" type="search" :placeholder="label" autocomplete="off" />
  </label>
</template>
<style scoped>
.search-field { position: relative; display: block; min-width: 0; }
.search-field :deep(.app-icon) { position: absolute; left: .75rem; top: 50%; transform: translateY(-50%); color: var(--c-text-muted); pointer-events: none; }
.search-field input { width: 100%; padding-left: 2.25rem; }
</style>
