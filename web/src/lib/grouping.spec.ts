import { describe, it, expect } from 'vitest'
import {
  speedTier, groupByTier, groupByCountry, buildMatrix, countryFlag, aliveRate, formatKbps, formatLatency,
} from '@/lib/grouping'
import type { Proxy } from '@/types'

const mk = (over: Partial<Proxy> = {}): Proxy => ({
  host: '1.1.1.1', port: 80, scheme: 'http', ...over,
})

describe('speedTier', () => {
  it('ultrafast for low latency + high speed', () => {
    expect(speedTier(mk({ latency_ms: 50, speed_kbps: 3000 }))).toBe('ultrafast')
  })
  it('fast tier', () => {
    expect(speedTier(mk({ latency_ms: 200, speed_kbps: 800 }))).toBe('fast')
  })
  it('medium tier', () => {
    expect(speedTier(mk({ latency_ms: 1000, speed_kbps: 100 }))).toBe('medium')
  })
  it('slow tier', () => {
    expect(speedTier(mk({ latency_ms: 2000, speed_kbps: 50 }))).toBe('slow')
  })
  it('auto when no data', () => {
    expect(speedTier(mk({ latency_ms: 5000, speed_kbps: 0 }))).toBe('auto')
  })
})

describe('groupByTier / groupByCountry', () => {
  const proxies: Proxy[] = [
    mk({ latency_ms: 50, speed_kbps: 3000, country: 'US' }),
    mk({ latency_ms: 200, speed_kbps: 800, country: 'US' }),
    mk({ latency_ms: 2000, speed_kbps: 50, country: 'CN' }),
  ]
  it('counts tiers', () => {
    const t = groupByTier(proxies)
    expect(t.ultrafast).toBe(1)
    expect(t.fast).toBe(1)
    expect(t.slow).toBe(1)
  })
  it('counts countries', () => {
    const c = groupByCountry(proxies)
    expect(c.US).toBe(2)
    expect(c.CN).toBe(1)
  })
})

describe('buildMatrix', () => {
  it('builds country x tier cells', () => {
    const proxies: Proxy[] = [
      mk({ latency_ms: 50, speed_kbps: 3000, country: 'US' }),
      mk({ latency_ms: 200, speed_kbps: 800, country: 'US' }),
      mk({ latency_ms: 2000, speed_kbps: 50, country: 'CN' }),
    ]
    const m = buildMatrix(proxies)
    expect(m.countries).toEqual(['CN', 'US'])
    expect(m.cells['US'].ultrafast).toBe(1)
    expect(m.cells['US'].fast).toBe(1)
    expect(m.cells['CN'].slow).toBe(1)
  })
})

describe('helpers', () => {
  it('countryFlag converts 2-letter code', () => {
    expect(countryFlag('US').codePointAt(0)).toBe(0x1f1fa)
  })
  it('countryFlag fallback for unknown', () => {
    expect(countryFlag('??')).toBe('🏳️')
    expect(countryFlag(undefined)).toBe('🏳️')
  })
  it('aliveRate computes percent', () => {
    expect(aliveRate(100, 25)).toBe(25)
    expect(aliveRate(0, 0)).toBe(0)
  })
  it('formatKbps formats', () => {
    expect(formatKbps(2048)).toBe('2.00 MB/s')
    expect(formatKbps(500)).toBe('500 KB/s')
    expect(formatKbps(undefined)).toBe('-')
  })
  it('formatLatency formats', () => {
    expect(formatLatency(150)).toBe('150 ms')
    expect(formatLatency(2000)).toBe('2.00 s')
    expect(formatLatency(undefined)).toBe('-')
  })
})
