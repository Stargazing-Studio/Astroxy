import type { Proxy, Tier } from '@/types'

export const TIERS: Tier[] = ['ultrafast', 'fast', 'medium', 'slow', 'auto']

export const TIER_LABELS: Record<string, string> = {
  ultrafast: 'Ultra Fast',
  fast: 'Fast',
  medium: 'Medium',
  slow: 'Slow',
  auto: 'Auto',
}

/**
 * Classify a proxy into a speed tier based on latency + speed.
 * <100ms & >2000KBps => ultrafast; <500ms & >500KBps => fast;
 * <1500ms => medium; <3000ms => slow; else auto.
 */
export function speedTier(p: Pick<Proxy, 'latency_ms' | 'speed_kbps'>): Tier {
  const lat = p.latency_ms ?? Infinity
  const spd = p.speed_kbps ?? 0
  if (lat < 100 && spd > 2000) return 'ultrafast'
  if (lat < 500 && spd > 500) return 'fast'
  if (lat < 1500) return 'medium'
  if (lat < 3000) return 'slow'
  return 'auto'
}

export interface TierCounts {
  ultrafast: number
  fast: number
  medium: number
  slow: number
  auto: number
}

export function groupByTier(proxies: Proxy[]): Record<string, number> {
  const counts: Record<string, number> = { ultrafast: 0, fast: 0, medium: 0, slow: 0, auto: 0 }
  for (const p of proxies) counts[speedTier(p)]++
  return counts
}

export function groupByCountry(proxies: Proxy[]): Record<string, number> {
  const counts: Record<string, number> = {}
  for (const p of proxies) {
    const c = p.country || '??'
    counts[c] = (counts[c] || 0) + 1
  }
  return counts
}

/** Build a Country × Tier matrix of counts. */
export function buildMatrix(
  proxies: Proxy[],
): { countries: string[]; tiers: Tier[]; cells: Record<string, Record<string, number>> } {
  const countries = new Set<string>()
  const cells: Record<string, Record<string, number>> = {}
  for (const p of proxies) {
    const c = p.country || '??'
    const t = speedTier(p)
    countries.add(c)
    if (!cells[c]) cells[c] = { ultrafast: 0, fast: 0, medium: 0, slow: 0, auto: 0 }
    cells[c][t]++
  }
  return { countries: [...countries].sort(), tiers: TIERS, cells }
}

export function countryFlag(code: string | undefined): string {
  if (!code || code.length !== 2 || code === '??') return '🏳️'
  const cc = code.toUpperCase()
  const A = 0x1f1e6
  return String.fromCodePoint(A + (cc.charCodeAt(0) - 65), A + (cc.charCodeAt(1) - 65))
}

export function aliveRate(total: number, alive: number): number {
  if (!total) return 0
  return (alive / total) * 100
}

export function formatKbps(kbps: number | undefined): string {
  if (kbps === undefined || kbps === null || Number.isNaN(kbps)) return '-'
  if (kbps >= 1024) return `${(kbps / 1024).toFixed(2)} MB/s`
  return `${kbps.toFixed(0)} KB/s`
}

export function formatLatency(ms: number | undefined): string {
  if (ms === undefined || ms === null || Number.isNaN(ms)) return '-'
  if (ms < 1000) return `${ms} ms`
  return `${(ms / 1000).toFixed(2)} s`
}

export function tierColor(tier: string): string {
  switch (tier) {
    case 'ultrafast':
      return '#22c55e'
    case 'fast':
      return '#84cc16'
    case 'medium':
      return '#f59e0b'
    case 'slow':
      return '#f97316'
    default:
      return '#64748b'
  }
}
