import type { AppConfig, CheckResponse, Group, Proxy, ProxyListResponse, Stats } from '@/types'

const BASE = '/api'

export interface FetchOptions {
  fetchImpl?: typeof fetch
}

function qs(params?: Record<string, string | number | boolean | undefined>): string {
  if (!params) return ''
  const u = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) {
    if (v === undefined || v === null || v === '') continue
    u.set(k, String(v))
  }
  const s = u.toString()
  return s ? `?${s}` : ''
}

async function handle<T>(res: Response): Promise<T> {
  if (!res.ok) {
    const text = await res.text().catch(() => '')
    throw new Error(`HTTP ${res.status}: ${text || res.statusText}`)
  }
  if (res.status === 204) return undefined as unknown as T
  const ct = res.headers.get('content-type') || ''
  if (ct.includes('application/json')) return (await res.json()) as T
  return (await res.text()) as unknown as T
}

export class ApiClient {
  private fetchImpl: typeof fetch
  constructor(fetchImpl: typeof fetch = globalThis.fetch.bind(globalThis)) {
    this.fetchImpl = fetchImpl
  }

  private async req<T>(path: string, init?: RequestInit): Promise<T> {
    const res = await this.fetchImpl(`${BASE}${path}`, init)
    return handle<T>(res)
  }

  stats(): Promise<Stats> {
    return this.req<Stats>('/stats')
  }

  proxies(params?: {
    country?: string
    scheme?: string
    alive?: boolean | string
    q?: string
    page?: number
    size?: number
  }): Promise<ProxyListResponse> {
    return this.req<ProxyListResponse>(`/proxies${qs(params as any)}`)
  }

  proxy(id: string): Promise<Proxy> {
    return this.req<Proxy>(`/proxies/${encodeURIComponent(id)}`)
  }

  check(): Promise<CheckResponse> {
    return this.req<CheckResponse>('/check', { method: 'POST' })
  }

  groups(): Promise<Group[]> {
    return this.req<Group[]>('/groups')
  }

  sub(params?: { group?: string; format?: string }): Promise<string> {
    return this.req<string>(`/sub${qs(params as any)}`)
  }

  config(): Promise<AppConfig> {
    return this.req<AppConfig>('/config')
  }

  saveConfig(cfg: AppConfig): Promise<AppConfig> {
    return this.req<AppConfig>('/config', {
      method: 'PUT',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify(cfg),
    })
  }
}

export const api = new ApiClient()
