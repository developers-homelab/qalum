// live.ts keeps the live views current (CN-075).
//
// One stream per tab, shared by whatever views are on screen: the server says
// which view has something new, and the view re-reads it through the endpoint
// it always used. The stream carries no data, so paging, permissions and the
// shape of every answer stay where they were.
//
// Without a stream -- before it says hello, after it breaks, behind a proxy
// that holds the response back -- the views poll at the server's interval as
// they used to, and the stream is tried again with a growing pause. Whichever
// is running, a view hears "refresh" and nothing else.
import { onMounted, onUnmounted, ref } from 'vue'
import * as api from './api'
import { ApiError } from './api'
import { onSessionLost, pollSeconds } from './session'

/** What a view can be told has changed. */
export type LiveKind = 'connections' | 'pending_users'

interface Subscriber {
  kinds: LiveKind[]
  refresh: () => void
}

interface StreamEvent {
  type: string
  interval_seconds?: number
  reason?: string
}

/** When the stream last said the views are current, in ms; 0 with no stream.
 * A view that read its table before this shows it as of this moment. */
export const confirmedAt = ref(0)
/** Whether changes are being pushed rather than polled for. */
export const streaming = ref(false)

const subscribers = new Set<Subscriber>()
let controller: AbortController | null = null
let pollTimer: number | undefined
let retryTimer: number | undefined
let graceTimer: number | undefined
let failures = 0

function notify(kind?: LiveKind): void {
  for (const s of subscribers) if (!kind || s.kinds.includes(kind)) s.refresh()
}

function startPolling(): void {
  if (pollTimer !== undefined) return
  pollTimer = window.setInterval(() => notify(), Math.max(1, pollSeconds.value) * 1000)
}

function stopPolling(): void {
  window.clearInterval(pollTimer)
  pollTimer = undefined
}

async function run(): Promise<void> {
  const mine = new AbortController()
  controller = mine
  let watchdog: number | undefined
  let streamInterval = pollSeconds.value
  // A stream that goes quiet is as good as gone: a heartbeat comes every
  // interval, so three missed ones end it and the views fall back to polling.
  const arm = (seconds: number) => {
    window.clearTimeout(watchdog)
    watchdog = window.setTimeout(() => mine.abort(), seconds * 1000)
  }
  let resume = false
  try {
    arm(Math.max(10, streamInterval * 3))
    const res = await api.openEvents(mine.signal)
    const reader = res.body!.getReader()
    const decoder = new TextDecoder()
    let buffered = ''
    for (;;) {
      const { value, done } = await reader.read()
      if (done) break
      buffered += decoder.decode(value, { stream: true })
      let newline: number
      while ((newline = buffered.indexOf('\n')) >= 0) {
        const line = buffered.slice(0, newline).trim()
        buffered = buffered.slice(newline + 1)
        if (!line) continue
        const event = JSON.parse(line) as StreamEvent
        switch (event.type) {
          case 'hello':
            failures = 0
            streaming.value = true
            stopPolling()
            if (typeof event.interval_seconds === 'number' && event.interval_seconds > 0) {
              streamInterval = event.interval_seconds
              pollSeconds.value = event.interval_seconds
            } else {
              streamInterval = pollSeconds.value
            }
            arm(Math.max(3, streamInterval * 3))
            confirmedAt.value = Date.now()
            // Whatever changed while there was no stream.
            notify()
            break
          case 'heartbeat':
            arm(Math.max(3, streamInterval * 3))
            confirmedAt.value = Date.now()
            break
          case 'end':
            // The session or its token no longer holds. Opening again
            // refreshes the token, or finds the session is over.
            resume = true
            break
          default:
            confirmedAt.value = Date.now()
            notify(event.type as LiveKind)
        }
      }
    }
  } catch (e) {
    if (e instanceof ApiError && e.status === 401) {
      if (controller === mine) {
        controller = null
        streaming.value = false
        confirmedAt.value = 0
      }
      stopPolling()
      window.clearTimeout(graceTimer)
      onSessionLost()
      return
    }
    // A stream that could not open or broke off: polling covers the views.
  } finally {
    window.clearTimeout(watchdog)
  }
  if (controller !== mine) return
  streaming.value = false
  confirmedAt.value = 0
  controller = null
  if (!subscribers.size) return
  startPolling()
  failures = resume ? 0 : failures + 1
  const pause = resume ? 0 : Math.min(60, 2 ** Math.min(failures, 6)) * 1000
  retryTimer = window.setTimeout(() => void run(), pause)
}

function start(): void {
  failures = 0
  // Until the stream says hello the views are not being told anything. An
  // interval after the views read, with still no hello, they read again and
  // poll from then on, as they would have with no stream at all.
  graceTimer = window.setTimeout(() => {
    if (streaming.value || pollTimer !== undefined) return
    notify()
    startPolling()
  }, Math.max(1, pollSeconds.value) * 1000)
  void run()
}

function stop(): void {
  const running = controller
  controller = null
  running?.abort()
  stopPolling()
  window.clearTimeout(retryTimer)
  window.clearTimeout(graceTimer)
  streaming.value = false
  confirmedAt.value = 0
}

/**
 * useLive keeps a view current while it is on screen: refresh runs whenever
 * one of kinds may have changed. The view still reads once when it mounts.
 */
export function useLive(kinds: LiveKind[], refresh: () => void): void {
  const subscriber: Subscriber = { kinds, refresh }
  onMounted(() => {
    subscribers.add(subscriber)
    if (subscribers.size === 1) start()
  })
  onUnmounted(() => {
    subscribers.delete(subscriber)
    if (!subscribers.size) stop()
  })
}
