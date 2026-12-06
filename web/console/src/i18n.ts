// i18n.ts ships the same language set as the CLI (CN-076): a management
// surface in a different set of languages from the tool it manages is a
// documentation problem forever after.
//
// No i18n library: the console has one flat message table and a chooser. A
// dependency here would be more code than the feature.

import { computed, ref } from 'vue'
import en from './locales/en'
import zhTW from './locales/zh-TW'
import ja from './locales/ja'

export type Messages = typeof en
export type LocaleName = 'en' | 'zh-TW' | 'ja'

const locales: Record<LocaleName, Messages> = { en, 'zh-TW': zhTW, ja }

export const localeNames: Array<{ id: LocaleName; label: string }> = [
  { id: 'en', label: 'English' },
  { id: 'zh-TW', label: '繁體中文' },
  { id: 'ja', label: '日本語' },
]

const STORAGE_KEY = 'qalum.console.locale'

function detect(): LocaleName {
  try {
    const saved = localStorage.getItem(STORAGE_KEY)
    if (saved && saved in locales) return saved as LocaleName
  } catch {
    // Storage can throw in a private window. A language preference is not
    // worth failing to render over.
  }
  for (const tag of navigator.languages ?? []) {
    if (tag.startsWith('zh')) return 'zh-TW'
    if (tag.startsWith('ja')) return 'ja'
    if (tag.startsWith('en')) return 'en'
  }
  return 'en'
}

export const locale = ref<LocaleName>(detect())

export function setLocale(name: LocaleName): void {
  locale.value = name
  document.documentElement.lang = name
  try {
    localStorage.setItem(STORAGE_KEY, name)
  } catch {
    // As above: a preference that cannot be saved is still usable this visit.
  }
}

/** t looks a key up in the active locale, falling back to English. */
export function t(key: keyof Messages, vars?: Record<string, string | number>): string {
  const table = locales[locale.value] ?? en
  let text: string = (table[key] as string) ?? (en[key] as string) ?? String(key)
  if (vars) {
    for (const [name, value] of Object.entries(vars)) {
      text = text.replaceAll(`{${name}}`, String(value))
    }
  }
  return text
}

export const messages = computed(() => locales[locale.value] ?? en)

/** A message that has not been rendered yet: the key and its variables, kept
 * apart so it can be rendered again in another language.
 *
 * Banners used to store the finished string. Switching language then left them
 * in the language they were raised in -- an English page with a Chinese
 * "created Alice Example" across the top -- because nothing remembered what
 * they had been made from. */
export interface Deferred {
  key: keyof Messages
  vars?: Record<string, string | number>
}

/** msg builds a deferred message, for a banner to render later. */
export function msg(key: keyof Messages, vars?: Record<string, string | number>): Deferred {
  return { key, vars }
}

/** render turns whatever a banner holds into text in the current language: a
 * deferred message, or a plain string from the server, which is passed through
 * because there is no key to look it up by. */
export function render(m: Deferred | string | null | undefined): string {
  if (!m) return ''
  if (typeof m === 'string') return m
  return t(m.key, m.vars)
}
