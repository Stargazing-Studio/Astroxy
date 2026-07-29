import { describe, it, expect, vi } from 'vitest'
import { ApiClient } from '@/api/client'

function mockFetch(status = 200, body: any, headers: Record<string, string> = {}) {
  const f = vi.fn(async (_input: RequestInfo | URL, _init?: RequestInit) => {
    const text = typeof body === 'string' ? body : JSON.stringify(body)
    const h = new Headers()
    for (const [k, v] of Object.entries({ 'content-type': 'application/json', ...headers })) h.set(k, v)
    return new Response(text, { status, headers: h })
  })
  return f
}

describe('ApiClient', () => {
  it('fetches stats and parses JSON', async () => {
    const f = mockFetch(200, { total: 10, alive: 5, by_country: { US: 3 } })
    const c = new ApiClient(f as any)
    const s = await c.stats()
    expect(s.total).toBe(10)
    expect(s.alive).toBe(5)
    expect(s.by_country?.US).toBe(3)
    expect(f).toHaveBeenCalledOnce()
    const url = (f.mock.calls[0][0] as string)
    expect(url).toContain('/api/stats')
  })

  it('passes query params for proxies', async () => {
    const f = mockFetch(200, { items: [], total: 0 })
    const c = new ApiClient(f as any)
    await c.proxies({ country: 'US', alive: 'true', page: 2, size: 50 })
    const url = f.mock.calls[0][0] as string
    expect(url).toContain('country=US')
    expect(url).toContain('alive=true')
    expect(url).toContain('page=2')
    expect(url).toContain('size=50')
  })

  it('POSTs to /check', async () => {
    const f = mockFetch(200, { job_id: 'abc' })
    const c = new ApiClient(f as any)
    const r = await c.check()
    expect(r.job_id).toBe('abc')
    const init = f.mock.calls[0][1] as RequestInit
    expect(init?.method).toBe('POST')
  })

  it('returns text for subscription endpoint', async () => {
    const f = mockFetch(200, 'proxies:\n  - foo', { 'content-type': 'text/yaml' })
    const c = new ApiClient(f as any)
    const t = await c.sub({ format: 'clash' })
    expect(typeof t).toBe('string')
    expect(t).toContain('proxies:')
  })

  it('PUTs config as JSON', async () => {
    const f = mockFetch(200, { ok: true })
    const c = new ApiClient(f as any)
    await c.saveConfig({ checker: { concurrency: 8 } } as any)
    const init = f.mock.calls[0][1] as RequestInit
    expect(init?.method).toBe('PUT')
    expect(String(init?.body)).toContain('concurrency')
    expect((init?.headers as any)['content-type']).toBe('application/json')
  })

  it('throws on non-ok status', async () => {
    const f = mockFetch(500, 'boom', { 'content-type': 'text/plain' })
    const c = new ApiClient(f as any)
    await expect(c.stats()).rejects.toThrow(/HTTP 500/)
  })
})
