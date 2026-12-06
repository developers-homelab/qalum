import { computed, ref } from 'vue'
import { ApiError, NetworkError } from './api'
import { msg } from './i18n'
import type { Deferred } from './i18n'
import { onSessionLost, permissions } from './session'

/** The legacy route wrappers require the named permission exactly. Owner-aware
 * credential routes use session.can instead, which also accepts the .any grant. */
export const hasPermission = (permission: string): boolean => permissions.value.includes(permission)

export function requestError(error: unknown): Deferred | string {
  if (error instanceof ApiError && error.status === 401) {
    onSessionLost()
    return ''
  }
  if (error instanceof NetworkError || error instanceof TypeError) return msg('errorUnreachable')
  if (error instanceof ApiError) return error.message || msg('errorGeneric')
  return msg('errorGeneric')
}

/** A failed refresh keeps the last successful data on screen. A first failure
 * never becomes an empty answer. Callers render error/stale separately from
 * action feedback, so a successful poll cannot erase an action result. */
export function useRequestState() {
  const loading = ref(true)
  const refreshing = ref(false)
  const loaded = ref(false)
  const failed = ref(false)
  const error = ref<Deferred | string>('')
  const stale = computed(() => loaded.value && failed.value)

  async function run(work: () => Promise<void>): Promise<boolean> {
    if (refreshing.value) return false
    refreshing.value = true
    loading.value = !loaded.value
    try {
      await work()
      loaded.value = true
      failed.value = false
      error.value = ''
      return true
    } catch (e) {
      error.value = requestError(e)
      failed.value = !!error.value
      return false
    } finally {
      refreshing.value = false
      loading.value = false
    }
  }

  return { loading, refreshing, loaded, failed, stale, error, run }
}
