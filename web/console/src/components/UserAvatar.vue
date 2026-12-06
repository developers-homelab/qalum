<script setup lang="ts">
// UserAvatar is a person's initial in a circle, with a dot saying whether the
// account is active. The dot is decoration: the status is always also said
// in words next to it, or in the dot's label when there is no room.
import { computed } from 'vue'
const props = defineProps<{ name: string; status?: string; statusLabel?: string }>()
const initial = computed(() => (props.name.trim()[0] ?? '?').toUpperCase())
</script>
<template>
  <span class="avatar" aria-hidden="true">{{ initial }}</span>
  <span v-if="status" class="avatar-dot" :class="`avatar-dot--${status}`" :title="statusLabel" role="img" :aria-label="statusLabel" />
</template>
<style scoped>
.avatar {
  display: inline-grid;
  place-items: center;
  inline-size: 2rem;
  block-size: 2rem;
  flex: none;
  border-radius: 50%;
  background: var(--c-selected);
  color: var(--c-accent);
  font-weight: 600;
  font-size: var(--text-sm);
}
.avatar-dot {
  display: inline-block;
  inline-size: .5rem;
  block-size: .5rem;
  flex: none;
  border-radius: 50%;
  background: var(--c-text-muted);
}
.avatar-dot--active { background: var(--c-ok); box-shadow: 0 0 0 3px color-mix(in srgb, var(--c-ok) 18%, transparent); }
.avatar-dot--suspended { background: var(--c-danger); }
</style>
