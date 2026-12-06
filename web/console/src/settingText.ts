// settingText puts a setting into words in the reader's language. A list
// item's field is looked up by its pattern: domains.3.host is domains.<n>.host.
import { locale, t } from './i18n'
import type { Messages } from './i18n'
import { settingTextEn, settingTextJa, settingTextZhTW } from './locales/settings'
import type { SettingText } from './locales/settings'

const tables: Record<string, Record<string, SettingText>> = {
  en: settingTextEn,
  'zh-TW': settingTextZhTW,
  ja: settingTextJa,
}

/** pattern turns the index segments of a flat key into <n>. */
export function pattern(name: string): string {
  return name.split('.').map((s) => (/^\d+$/.test(s) ? '<n>' : s)).join('.')
}

function textOf(name: string): SettingText | undefined {
  const key = pattern(name)
  return tables[locale.value]?.[key] ?? settingTextEn[key]
}

/** settingLabel is a setting's name in words, or its key when it has none. */
export const settingLabel = (name: string) => textOf(name)?.label ?? name

/** settingHelp is what a setting does, or ''. */
export const settingHelp = (name: string) => textOf(name)?.help ?? ''

/** providerLabel names the place a value comes from. */
export function providerLabel(provider: string): string {
  return t(`settingsProvider_${provider}` as keyof Messages)
}

/** sourceLabel names where a configuration value came from. */
export function sourceLabel(source: string): string {
  return t(`settingsSource_${source}` as keyof Messages)
}

/** applyLabel says when a change takes effect. */
export function applyLabel(apply: string): string {
  return t(`settingsApply_${apply}` as keyof Messages)
}

/** enumLabel puts one value of an enumerated setting into words. */
export function enumLabel(name: string, value: string): string {
  const key = pattern(name)
  if (key === 'identity.registration' || key === 'identity.providers.<n>.registration') {
    if (value === 'auto') return t('oidcTagRegAuto')
    if (value === 'disabled') return t('oidcTagRegDisabled')
    if (value === 'approval') return t('oidcTagRegApproval')
  }
  if (key === 'remote.access') {
    if (value === 'allow') return t('remoteAllow')
    if (value === 'deny') return t('remoteDeny')
  }
  return value
}
