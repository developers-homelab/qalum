<script setup lang="ts">
// TunnelAddress is a live tunnel's public host as the console shows it: a
// link to the tunnel, opened in a new tab so the view it sits in stays where
// it was, with a button beside it that copies the same URL. The live tables
// and the overview's latest connections both draw it.
//
// Each row owns one, keyed by session id, so the copy feedback stays on its
// row across the polling refresh that replaces the connection objects.
import { computed, onUnmounted, ref } from 'vue'
import { tunnelUrl } from '../format'
import { t } from '../i18n'
import AppIcon from './AppIcon.vue'

const props = defineProps<{ host?: string; prefix: string }>()

const url = computed(() => tunnelUrl(props.host))
const copied = ref(false)
const copyFailed = ref(false)
let copiedTimer: number | undefined

async function copy() {
  copyFailed.value = false
  try {
    // An insecure origin has no navigator.clipboard at all; that throws here
    // and lands in the same manual fallback as a refused write.
    await navigator.clipboard.writeText(url.value)
    copied.value = true
    window.clearTimeout(copiedTimer)
    copiedTimer = window.setTimeout(() => { copied.value = false }, 2000)
  } catch {
    copied.value = false
    copyFailed.value = true
  }
}
onUnmounted(() => window.clearTimeout(copiedTimer))
</script>

<template>
  <span v-if="url" class="tunnel-address">
    <a :href="url" target="_blank" rel="noopener noreferrer">
      <code class="id">{{ host }}</code><span class="sr-only">{{ t('opensInNewTab') }}</span>
    </a>
    <button
      type="button"
      class="tunnel-copy"
      :aria-label="copied ? t('uxCopied') : t('copyTunnelUrl', { host: host ?? '' })"
      :title="copied ? t('uxCopied') : t('copyUrl')"
      @click="copy"
    >
      <AppIcon :name="copied ? 'check' : 'copy'" :size="18" />
    </button>
  </span>
  <!-- No public host (no tunnel domain configured) leaves only the prefix,
       which is not an address: no link, nothing to copy. -->
  <code v-else class="id">{{ host || prefix }}</code>
  <span v-if="copyFailed" class="cell-sub" role="status">{{ t('copyTunnelUrlFailed') }}</span>
</template>

<style scoped>
.tunnel-address {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
}

/* The "opens in a new tab" text is .sr-only, which is absolutely positioned.
   Without a positioned ancestor inside the table's scroller it escaped the
   scroller's clip, and on the overview at 390px -- where the host does not
   wrap -- it sat past the right edge and widened the whole page. */
.tunnel-address a {
  position: relative;
}

/* The same 44px target as the Close button on a row: an icon is a smaller
   thing to aim at than a word, not a reason for a smaller control. */
.tunnel-copy {
  min-width: 2.75rem;
  padding: 0;
}
</style>
