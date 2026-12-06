<script setup lang="ts">
// Notice is the one place a message or an error is shown, so an action that
// failed and an action that worked look like each other rather than like two
// different applications.
import { computed } from 'vue'
import { render, t } from '../i18n'
import type { Deferred } from '../i18n'

// A banner takes either a deferred message -- a key plus its variables, which
// renders in whatever language is current -- or a plain string, which is what
// the server said and has no key to look up. It used to take only the finished
// string, so switching language left every banner in the language it was
// raised in.
const props = defineProps<{
  message: Deferred | string | null
  kind?: 'error' | 'ok'
  /** Offers a retry inside the banner. The retry belongs to the error, not
   *  beside it: a button under an empty page would look like an answer. */
  retry?: boolean
  dismissible?: boolean
}>()
defineEmits<{ dismiss: []; retry: [] }>()

const text = computed(() => render(props.message))

// An error announced politely waits for the screen reader to finish whatever
// it was saying, which for "that did not work" is the wrong priority. The
// login page already used alert for the same job; this makes the rest of the
// console agree with it.
const live = computed(() => (props.kind === 'error' ? 'alert' : 'status'))
</script>

<template>
  <div v-if="text" class="notice" :class="`notice--${kind ?? 'ok'}`" :role="live">
    <span class="notice__text">{{ text }}</span>
    <button v-if="retry" class="link" @click="$emit('retry')">{{ t('retry') }}</button>
    <button v-if="dismissible !== false" class="link" @click="$emit('dismiss')">{{ t('dismiss') }}</button>
  </div>
</template>

<style scoped>
.notice {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--space-3);
  padding: var(--space-3);
  background: var(--c-surface);
  border: 1px solid var(--c-line);
  border-left-width: 3px;
  border-radius: var(--radius-1);
  margin-bottom: var(--space-4);
}

.notice--ok {
  border-left-color: var(--c-ok);
}

.notice--error {
  border-left-color: var(--c-danger);
}

.notice__text {
  flex: 1;
  min-width: 12rem;
}
</style>
