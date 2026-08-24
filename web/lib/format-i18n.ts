// Locale-aware formatting helpers that complement lib/format.ts. These read a
// Locale (from lib/i18n) so relative time and byte/speed suffixes render in the
// active language.
import type { Locale } from './i18n'

const relUnits: Record<Locale, { now: string; m: (n: number) => string; h: (n: number) => string; d: (n: number) => string; dash: string }> = {
  'zh-CN': {
    now: '刚刚',
    m: (n) => `${n} 分钟前`,
    h: (n) => `${n} 小时前`,
    d: (n) => `${n} 天前`,
    dash: '—',
  },
  en: {
    now: 'Just now',
    m: (n) => `${n}m ago`,
    h: (n) => `${n}h ago`,
    d: (n) => `${n}d ago`,
    dash: '-',
  },
}

const byteSizes: Record<Locale, string[]> = {
  'zh-CN': ['B', 'KB', 'MB', 'GB', 'TB'],
  en: ['B', 'KB', 'MB', 'GB', 'TB'],
}

// formatRelativeTimeI18n renders "x ago" in the active locale.
export function formatRelativeTimeI18n(
  dateInput: string | Date | null | undefined,
  locale: Locale,
): string {
  if (!dateInput) return relUnits[locale].dash
  const date = dateInput instanceof Date ? dateInput : new Date(dateInput)
  if (Number.isNaN(date.getTime())) return relUnits[locale].dash
  const diffMs = Date.now() - date.getTime()
  if (diffMs < 60000) return relUnits[locale].now
  const diffMins = Math.floor(diffMs / 60000)
  const diffHours = Math.floor(diffMs / 3600000)
  const diffDays = Math.floor(diffMs / 86400000)
  if (diffMins < 60) return relUnits[locale].m(diffMins)
  if (diffHours < 24) return relUnits[locale].h(diffHours)
  return relUnits[locale].d(diffDays)
}

// formatBytesI18n renders bytes in the active locale (sizes share units across
// locales today but are factored for future CJK spacing).
export function formatBytesI18n(bytes: number, locale: Locale): string {
  if (!bytes || bytes <= 0) return `0 ${byteSizes[locale][0]}`
  const k = 1024
  const sizes = byteSizes[locale]
  const i = Math.min(Math.floor(Math.log(bytes) / Math.log(k)), sizes.length - 1)
  return `${parseFloat((bytes / Math.pow(k, i)).toFixed(1))} ${sizes[i]}`
}

// formatSpeedI18n renders a byte-per-second rate in the active locale. Suffix is
// locale-aware so zh-CN can render "/秒" if needed (today identical to en).
const speedSuffix: Record<Locale, string> = {
  'zh-CN': '/s',
  en: '/s',
}
export function formatSpeedI18n(bytesPerSecond: number, locale: Locale): string {
  return `${formatBytesI18n(bytesPerSecond, locale)}${speedSuffix[locale]}`
}

// formatDateTimeI18n renders an absolute date+time (e.g. a "created at" column)
// in the active locale, instead of the host default that toLocaleString() with
// no argument would pick. Returns the em-dash placeholder for empty/invalid
// input so callers can render the same "no value" marker everywhere.
export function formatDateTimeI18n(
  dateInput: string | Date | null | undefined,
  locale: Locale,
): string {
  if (!dateInput) return relUnits[locale].dash
  const date = dateInput instanceof Date ? dateInput : new Date(dateInput)
  if (Number.isNaN(date.getTime())) return relUnits[locale].dash
  return new Intl.DateTimeFormat(locale, {
    year: 'numeric',
    month: 'short',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  }).format(date)
}
