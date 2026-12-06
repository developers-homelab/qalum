<script setup lang="ts">
// LoadMore is the one "load more" every paged list shows (CN-042): there when
// the server says another page follows, busy while it is being read.
import { t } from '../i18n'

defineProps<{
  /** The next page's cursor; empty means this is the last page. */
  cursor: string
  /** True while the next page is being read. */
  loading: boolean
  disabled?: boolean
}>()
defineEmits<{ more: [] }>()
</script>

<template>
  <div v-if="cursor" class="more">
    <button :disabled="loading || disabled" @click="$emit('more')">{{ loading ? t('loading') : t('loadMore') }}</button>
  </div>
</template>

<style scoped>
.more {
  margin-top: var(--space-4);
}
</style>
