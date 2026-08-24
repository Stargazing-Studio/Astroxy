// Formatting helpers shared across the UI.
//
// NOTE: prefer the locale-aware variants in `lib/format-i18n.ts`
// (formatBytesI18n / formatSpeedI18n / formatRelativeTimeI18n) for any user-
// facing string; pass the `locale` from `useI18n()`. These non-i18n helpers are
// kept only so legacy imports (e.g. `lib/mock-data.ts` re-export) keep resolving
// and for any context where the locale is genuinely unavailable.

// Format bytes into a human-readable string.
export function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return '0 B'
  const k = 1024
  const sizes = ['B', 'KB', 'MB', 'GB', 'TB']
  const i = Math.min(Math.floor(Math.log(bytes) / Math.log(k)), sizes.length - 1)
  return `${parseFloat((bytes / Math.pow(k, i)).toFixed(1))} ${sizes[i]}`
}

// Format a byte-per-second rate.
export function formatSpeed(bytesPerSecond: number): string {
  return `${formatBytes(bytesPerSecond)}/s`
}

// Format an ISO timestamp (or Date) as a relative "x ago" string.
export function formatRelativeTime(dateInput: string | Date | null | undefined): string {
  if (!dateInput) return '-'
  const date = dateInput instanceof Date ? dateInput : new Date(dateInput)
  if (Number.isNaN(date.getTime())) return '-'
  const diffMs = Date.now() - date.getTime()
  if (diffMs < 0) return 'Just now'
  const diffMins = Math.floor(diffMs / 60000)
  const diffHours = Math.floor(diffMs / 3600000)
  const diffDays = Math.floor(diffMs / 86400000)

  if (diffMins < 1) return 'Just now'
  if (diffMins < 60) return `${diffMins}m ago`
  if (diffHours < 24) return `${diffHours}h ago`
  return `${diffDays}d ago`
}
