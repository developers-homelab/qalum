// paging.ts: what every paged list in the console does with a page (CN-042).
//
// The server answers at most one page and says where the next begins. A view
// keeps what it has read and the cursor after it; "load more" appends the next
// page; a refresh -- a poll, or a reload after a change -- reads again as many
// pages as the view had, so rows already brought in do not vanish because the
// list was refreshed.
import { ref } from 'vue'
import type { Ref } from 'vue'

/** OnePage is a page of items and the cursor of the page after it. */
export interface OnePage<T> {
  items: T[]
  next: string
}

/** appendPage adds a page to what is shown, skipping any row already there
 * (a row that moved between two pages while they were read). */
export function appendPage<T>(shown: T[], page: T[], key: (item: T) => string): T[] {
  const known = new Set(shown.map(key))
  return shown.concat(page.filter((item) => !known.has(key(item))))
}

/** readPages reads `pages` pages from the start, as one list, stopping early
 * at the last page. It is how a refresh keeps the depth a view had. */
export async function readPages<T>(
  fetchPage: (cursor: string) => Promise<OnePage<T>>,
  pages: number,
  key: (item: T) => string,
): Promise<OnePage<T>> {
  let items: T[] = []
  let cursor = ''
  const seen = new Set<string>()
  for (let i = 0; i < Math.max(1, pages); i++) {
    const page = await fetchPage(cursor)
    items = appendPage(items, page.items, key)
    cursor = page.next
    if (!cursor) break
    // A cursor handed back twice would loop for ever: a server fault, said.
    if (seen.has(cursor)) throw new Error('the server returned the same page twice')
    seen.add(cursor)
  }
  return { items, next: cursor }
}

/** usePagedList is one paged list in a view: what is shown, the cursor after
 * it, and how many pages a reload reads again. run is the view's request
 * state runner, so loading, staleness and errors stay where they were. */
export function usePagedList<T>(
  items: Ref<T[]>,
  run: (work: () => Promise<void>) => Promise<unknown>,
  fetchPage: (cursor: string) => Promise<OnePage<T>>,
  key: (item: T) => string,
) {
  const cursor = ref('')
  const pages = ref(1)
  const loadingMore = ref(false)
  async function load() {
    await run(async () => {
      const page = await readPages(fetchPage, pages.value, key)
      items.value = page.items
      cursor.value = page.next
    })
  }
  async function loadMore() {
    if (!cursor.value || loadingMore.value) return
    loadingMore.value = true
    try {
      await run(async () => {
        const page = await fetchPage(cursor.value)
        items.value = appendPage(items.value, page.items, key)
        cursor.value = page.next
        pages.value++
      })
    } finally {
      loadingMore.value = false
    }
  }
  /** reset forgets the depth: a new filter starts from its first page. */
  function reset() {
    pages.value = 1
    cursor.value = ''
  }
  return { cursor, loadingMore, load, loadMore, reset }
}

/** readAll reads every page. Only for lists that are small by nature -- the
 * roles -- where one page and a "load more" would be ceremony. */
export async function readAll<T>(fetchPage: (cursor: string) => Promise<OnePage<T>>, key: (item: T) => string): Promise<T[]> {
  return (await readPages(fetchPage, Number.MAX_SAFE_INTEGER, key)).items
}
