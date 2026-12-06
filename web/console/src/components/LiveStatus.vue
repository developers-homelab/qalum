<script setup lang="ts">
// LiveStatus is the line that says the live view is alive.
//
// The table rewrites itself every few seconds (CN-075) with nothing on screen
// to say so, which leaves an operator unable to tell a quiet deployment from a
// poll that stopped answering ten minutes ago. A visible timestamp is the
// cheapest thing that distinguishes them.
//
// It is also where the polite live region goes. Putting aria-live on the table
// body would announce eight columns every five seconds, which is hostile; a
// count that is re-read only when it changes is the useful half.
import { computed } from 'vue'
import { clock } from '../format'
import { t } from '../i18n'

const props = defineProps<{ count: number; at: number; node?: string; busy?: boolean }>()

const stamp = computed(() => (props.at ? clock(props.at) : ''))
</script>

<template>
  <div class="live">
    <span class="live__dot" :class="{ 'live__dot--busy': busy }" aria-hidden="true"></span>
    <!-- The count is announced, the timestamp is not: a screen reader does not
         need to hear the clock tick. -->
    <span aria-live="polite">{{ t('openCount', { count }) }}</span>
    <span v-if="stamp" class="muted">· {{ t('updatedAt', { time: stamp }) }}</span>
    <span v-if="node" class="tag tag--brass">{{ node }}</span>
  </div>
</template>

<style scoped>
.live {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
  color: var(--c-text-muted);
  font-size: var(--text-sm);
  margin-bottom: var(--space-3);
}

.live__dot {
  width: 0.5rem;
  height: 0.5rem;
  border-radius: 50%;
  background: var(--c-ok);
  box-shadow: 0 0 0 3px color-mix(in srgb, var(--c-ok) 22%, transparent);
}

.live__dot--busy {
  background: var(--c-accent);
  box-shadow: 0 0 0 3px color-mix(in srgb, var(--c-accent) 22%, transparent);
}
</style>
