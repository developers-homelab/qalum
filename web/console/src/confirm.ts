// confirm.ts replaces window.confirm for the actions that end something.
//
// The native dialog had to go for a reason better than its appearance. It is
// blocking, it cannot be translated, and -- the part that matters -- a browser
// that has offered "prevent this page from creating additional dialogs" and
// been taken up on it returns false from every subsequent call. After that,
// every Close, Revoke, Suspend and Delete in the console silently does
// nothing, with no error and no sign that anything was refused. An operator
// closing a tunnel they need closed would have no way to tell.
//
// The replacement is a <dialog> opened with showModal(), which brings the
// focus trap, the backdrop, Escape, and inertness of the page behind it from
// the platform rather than from three hundred lines of our own. Nothing about
// it touches the CSP: ::backdrop is styleable from the linked stylesheet like
// anything else.
//
// The signature stays shaped like the thing it replaces --
//
//   if (!(await ask({ message: msg('closeConfirm', { host }) }))) return
//
// -- so the call sites keep their control flow, and the comments explaining
// why each of them asks in the first place stay attached to the code they are
// about.

import { ref } from 'vue'
import type { Deferred } from './i18n'

export interface Ask {
  context?: { label: string; value: string }[]
  /** What is about to happen, and what it costs. The existing copy already
   *  states the consequence rather than the action, and that is the half
   *  worth keeping. */
  message: Deferred | string
  /** A second paragraph, for the case where the server came back with
   *  something the first prompt could not have known -- live tunnels blocking
   *  a delete, say. */
  detail?: Deferred | string
  /** The label on the button that proceeds. Defaults to a plain Confirm. */
  confirmLabel?: Deferred | string
  /** Marks the proceeding button as destructive. */
  danger?: boolean
}

interface Pending extends Ask {
  opener: HTMLElement | null
  settle: (ok: boolean) => void
}

export const pending = ref<Pending | null>(null)

/**
 * ask puts the question and resolves to what was answered.
 *
 * One question is open at a time. A second call while one is pending answers
 * the first with false rather than stacking dialogs: two modal questions on
 * screen at once is a state no one can answer correctly.
 */
export function ask(question: Ask): Promise<boolean> {
  if (pending.value) {
    pending.value.settle(false)
    pending.value = null
  }
  return new Promise<boolean>((resolve) => {
    const settle = (ok: boolean) => {
      if (pending.value?.settle === settle) pending.value = null
      resolve(ok)
    }
    pending.value = { ...question, settle, opener: document.activeElement instanceof HTMLElement ? document.activeElement : null }
  })
}
