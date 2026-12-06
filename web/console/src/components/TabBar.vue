<script setup lang="ts">
// TabBar is the one tab list: the settings scopes and the access management
// pages both use it. It is the ARIA tab pattern -- the selected tab is the
// only one in the Tab order, the arrows, Home and End move and activate --
// and the parent decides what selecting does, usually changing the route.
//
// It used to be written twice, once per page, with different padding, colour
// and weight for the same control.
import { nextTick } from 'vue'

export interface TabItem {
  id: string
  label: string
  /** A number shown beside the label, such as how many await approval. */
  count?: number | null
  /** What the count means, for assistive technology. */
  countLabel?: string
}

const props = defineProps<{
  tabs: TabItem[]
  active: string
  /** The tab list's accessible name. */
  label: string
  /** Each tab's id is `${idPrefix}-${tab.id}`. */
  idPrefix: string
  /** The id of the tab panel every tab controls. */
  panel: string
}>()
const emit = defineEmits<{ select: [id: string] }>()

async function onKey(event: KeyboardEvent, index: number) {
  const last = props.tabs.length - 1
  const to = { ArrowRight: index === last ? 0 : index + 1, ArrowLeft: index === 0 ? last : index - 1, Home: 0, End: last }[event.key]
  if (to === undefined) return
  event.preventDefault()
  const id = props.tabs[to].id
  emit('select', id)
  // The parent usually answers by changing the route; the tab to focus is the
  // one that is selected once it has.
  await nextTick()
  requestAnimationFrame(() => document.getElementById(`${props.idPrefix}-${id}`)?.focus())
}
</script>

<template>
  <div class="tab-bar" role="tablist" :aria-label="label">
    <button
      v-for="(tab, i) in tabs"
      :id="`${idPrefix}-${tab.id}`"
      :key="tab.id"
      class="tab-bar__tab"
      role="tab"
      type="button"
      :aria-selected="active === tab.id"
      :aria-controls="panel"
      :tabindex="active === tab.id ? 0 : -1"
      @click="emit('select', tab.id)"
      @keydown="onKey($event, i)"
    >
      {{ tab.label }}
      <template v-if="tab.count">
        <span class="count" aria-hidden="true">{{ tab.count }}</span>
        <span v-if="tab.countLabel" class="sr-only">({{ tab.countLabel }})</span>
      </template>
    </button>
  </div>
</template>

<style scoped>
.tab-bar {
  display: flex;
  gap: var(--space-1);
  border-bottom: 1px solid var(--c-line);
  margin-bottom: var(--space-5);
  overflow-x: auto;
}

.tab-bar__tab {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  border: 0;
  border-bottom: 2px solid transparent;
  border-radius: 0;
  background: none;
  padding: var(--space-3) var(--space-4);
  color: var(--c-text-muted);
  white-space: nowrap;
  min-height: 2.75rem;
}

.tab-bar__tab[aria-selected='true'] {
  color: var(--c-accent);
  border-bottom-color: var(--c-accent);
  font-weight: 600;
}

.tab-bar__tab:hover:not([aria-selected='true']) {
  color: var(--c-text);
}
</style>
