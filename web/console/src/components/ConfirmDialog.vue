<script setup lang="ts">
// The one dialog, mounted once by the shell. See confirm.ts for why it exists
// and what is wrong with the thing it replaces.
import { onBeforeUnmount, ref, watch } from 'vue'
import { pending } from '../confirm'
import { render, t } from '../i18n'
import { trapDialogTab } from '../dialogFocus'

const el = ref<HTMLDialogElement | null>(null)
const cancelButton = ref<HTMLButtonElement | null>(null)
let returnFocus: HTMLElement | null = null

// showModal() is what puts the dialog in the top layer and makes the rest of
// the page inert. Calling it on an already-open dialog throws, hence the
// open check.
watch(pending, (question) => {
  const dialog = el.value
  if (!dialog) return
  if (question) {
    if (!dialog.open) {
      returnFocus = question.opener
      dialog.showModal()
    }
    // Also reset focus when one question replaces another in the same dialog.
    cancelButton.value?.focus({ preventScroll: true })
  } else if (dialog.open) {
    const opener = returnFocus
    returnFocus = null
    dialog.close()
    requestAnimationFrame(() => {
      if (pending.value || dialog.open) return
      const target = opener?.isConnected ? opener : document.getElementById('content')
      target?.focus({ preventScroll: true })
    })
  }
}, { flush: 'post' })

/** A dismissal that did not come from a button -- Escape, or the backdrop --
 *  is an answer, and the answer is no. Without this the promise never
 *  settles and the caller's busy flag stays set forever. */
function onClose() {
  if (!el.value?.open) pending.value?.settle(false)
}
onBeforeUnmount(() => pending.value?.settle(false))
</script>

<template>
  <dialog ref="el" class="dialog qalum-frame" aria-labelledby="dialog-message" :aria-describedby="pending?.detail ? 'dialog-detail' : undefined" @cancel.prevent="pending?.settle(false)" @close="onClose" @keydown="trapDialogTab">
    <div v-if="pending" class="qalum-frame__inner dialog__body">
      <p id="dialog-message" class="dialog__message">{{ render(pending.message) }}</p>
      <dl v-if="pending.context" class="confirm-context"><div v-for="row in pending.context" :key="row.label"><dt>{{ row.label }}</dt><dd>{{ row.value }}</dd></div></dl>
      <p v-if="pending.detail" id="dialog-detail" class="dialog__detail">{{ render(pending.detail) }}</p>

      <div class="dialog__actions">
        <button ref="cancelButton" type="button" autofocus @click="pending.settle(false)">{{ t('cancel') }}</button>
        <button
          type="button"
          class="dialog__go"
          :class="pending.danger ? 'danger' : 'primary'"
          @click="pending.settle(true)"
        >
          {{ pending.confirmLabel ? render(pending.confirmLabel) : t('confirm') }}
        </button>
      </div>
    </div>
  </dialog>
</template>

<style scoped>
.dialog {
  max-width: min(30rem, calc(100vw - 2rem));
  border: 0;
  color: var(--c-text);
}

.dialog::backdrop {
  background: rgb(2 4 8 / 0.62);
}

.dialog__body {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  padding: var(--space-5);
}

.dialog__message {
  font-size: var(--text-lg);
  line-height: var(--leading-tight);
}

.dialog__detail {
  color: var(--c-text-muted);
}

.dialog__actions {
  display: flex;
  justify-content: flex-end;
  gap: var(--space-2);
}

/* The proceeding button is last and visually distinct, so the destructive
   answer is never the one the eye lands on first. */
.dialog__go {
  order: 2;
}
</style>
