import { test, expect, type Page } from '@playwright/test'
import { connections, mockConsole } from './fixtures'

// live.spec.ts covers CN-075: the live views are told what changed over the
// event stream and re-read it then, and poll only while there is no stream.
//
// A route cannot answer with a stream that stays open, so the page's own
// fetch serves /events: a ReadableStream the test writes lines into. Counting
// in the page is exact, where a route handler hears of a request a moment late.

interface Live {
  push(event: Record<string, unknown>): void
  end(): void
  opened: number
  fetches: Record<string, number>
}

async function serveStream(page: Page) {
  await page.addInitScript(() => {
    const send = window.fetch
    const live = { push: (_: unknown) => {}, end: () => {}, opened: 0, fetches: {} as Record<string, number> }
    Object.assign(window, { live })
    window.fetch = (input, init) => {
      const url = String(input)
      const path = url.slice(url.indexOf('/v1/console') + '/v1/console'.length).split('?')[0]
      live.fetches[path] = (live.fetches[path] ?? 0) + 1
      if (path !== '/events') return send(input, init)
      live.opened++
      const encoder = new TextEncoder()
      const body = new ReadableStream<Uint8Array>({
        start(controller) {
          live.push = (event) => controller.enqueue(encoder.encode(JSON.stringify(event) + '\n'))
          live.end = () => controller.close()
          init?.signal?.addEventListener('abort', () => { try { controller.error(new DOMException('aborted', 'AbortError')) } catch { /* closed */ } })
        },
      })
      return Promise.resolve(new Response(body, { status: 200, headers: { 'Content-Type': 'application/x-ndjson' } }))
    }
  })
  return {
    push: (event: Record<string, unknown>) => page.evaluate((e) => (window as unknown as { live: Live }).live.push(e), event),
    end: () => page.evaluate(() => (window as unknown as { live: Live }).live.end()),
    opened: () => page.evaluate(() => (window as unknown as { live: Live }).live.opened),
    fetches: (path: string) => page.evaluate((p) => (window as unknown as { live: Live }).live.fetches[p] ?? 0, path),
  }
}

test('a live view re-reads when told, and polls only while there is no stream', async ({ page }) => {
  await page.clock.install({ time: new Date('2026-09-10T11:59:59+08:00') })
  await page.clock.pauseAt(new Date('2026-09-10T12:00:00+08:00'))
  const live = await serveStream(page)
  await mockConsole(page, { pollSeconds: 2 })
  await page.goto('/console/overview')
  await expect(page.getByText('harbor-tpe-01', { exact: false }).first()).toBeVisible()
  await expect.poll(live.opened).toBe(1)
  expect(await live.fetches('/admin/connections')).toBe(1)

  // Hello: whatever changed before the stream was up is read once.
  await live.push({ type: 'hello', node: 'harbor-tpe-01', interval_seconds: 2 })
  await expect.poll(() => live.fetches('/admin/connections')).toBe(2)
  await expect.poll(() => live.fetches('/admin/users/pending')).toBe(2)

  // With the stream up, nothing is read just because time passed.
  for (let i = 0; i < 4; i++) {
    await page.clock.fastForward(2000)
    await live.push({ type: 'heartbeat' })
  }
  expect(await live.fetches('/admin/connections')).toBe(2)

  // Told of a change, the view re-reads. The overview is one view of both.
  await live.push({ type: 'connections' })
  await expect.poll(() => live.fetches('/admin/connections')).toBe(3)
  await live.push({ type: 'pending_users' })
  await expect.poll(() => live.fetches('/admin/users/pending')).toBe(4)
  expect(await live.fetches('/admin/connections')).toBe(4)

  // The stream ends: the view polls again at the server's interval, and the
  // stream is tried again.
  await live.end()
  await page.clock.fastForward(2100)
  await expect.poll(() => live.fetches('/admin/connections')).toBeGreaterThanOrEqual(5)
  await page.clock.fastForward(2000)
  await expect.poll(live.opened).toBeGreaterThanOrEqual(2)
})

test('a stream that never says hello leaves the view polling', async ({ page }) => {
  // A proxy that holds the response back looks like this: the request is
  // open and nothing arrives.
  await page.clock.install({ time: new Date('2026-09-10T11:59:59+08:00') })
  await page.clock.pauseAt(new Date('2026-09-10T12:00:00+08:00'))
  const live = await serveStream(page)
  await mockConsole(page, { pollSeconds: 2, permissions: ['tunnels:read'] })
  await page.goto('/console/mine')
  await expect(page.getByText('harbor', { exact: false }).first()).toBeVisible()
  expect(await live.fetches('/me/connections')).toBe(1)
  await page.clock.fastForward(2100)
  await expect.poll(() => live.fetches('/me/connections')).toBe(2)
  await page.clock.fastForward(2000)
  await expect.poll(() => live.fetches('/me/connections')).toBe(3)
})

test('uptime and the update time keep moving while the stream says nothing changed', async ({ page }) => {
  await page.clock.install({ time: new Date('2026-09-10T11:59:59+08:00') })
  await page.clock.pauseAt(new Date('2026-09-10T12:00:00+08:00'))
  const live = await serveStream(page)
  await mockConsole(page, { pollSeconds: 60, permissions: ['tunnels:read'] })
  await page.goto('/console/mine')
  const uptime = page.getByRole('row').filter({ hasText: 'harbor.qalum.example.test' }).locator('td.num').first()
  // connections[0] has been up 3650 s: 1h 0m.
  await expect(uptime).toHaveText('1h 0m')
  await live.push({ type: 'hello', interval_seconds: 60 })
  await expect.poll(() => live.fetches('/me/connections')).toBe(2)
  await page.clock.fastForward(60_000)
  await live.push({ type: 'heartbeat' })
  await expect(uptime).toHaveText('1h 1m')
  await expect(page.getByText(/updated 12:01:00/)).toBeVisible()
  expect(await live.fetches('/me/connections')).toBe(2)
  expect(connections[0].elapsed_seconds).toBe(3650)
})
