import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { api, ApiError } from '@/lib/api'

// ---- test helpers ----------------------------------------------------------

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'content-type': 'application/json' },
  })
}

function setSession(token: string | null) {
  if (token == null) {
    window.localStorage.removeItem('ep_session')
  } else {
    window.localStorage.setItem('ep_session', JSON.stringify({ token, expiry: Date.now() + 60000 }))
  }
}

function lastCall() {
  const calls = (globalThis.fetch as unknown as ReturnType<typeof vi.fn>).mock.calls
  return calls[calls.length - 1] as [string, RequestInit]
}

// ---- tests -----------------------------------------------------------------

describe('api client', () => {
  beforeEach(() => {
    vi.stubGlobal('fetch', vi.fn())
    window.localStorage.clear()
    // jsdom lacks window.location.assign; stub it.
    Object.defineProperty(window, 'location', {
      value: {
        pathname: '/dashboard',
        assign: vi.fn(),
        href: 'http://localhost/dashboard',
      },
      writable: true,
    })
  })

  afterEach(() => {
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
  })

  it('attaches the bearer token from localStorage on protected calls', async () => {
    setSession('tok-123')
    ;(globalThis.fetch as unknown as ReturnType<typeof vi.fn>).mockResolvedValue(
      jsonResponse({ totalNodes: 0 }),
    )
    await api.stats.get()
    const [url, init] = lastCall()
    expect(url).toBe('/api/stats')
    expect(init?.headers).toMatchObject({ Authorization: 'Bearer tok-123' })
  })

  it('omits the auth header on public endpoints (login)', async () => {
    ;(globalThis.fetch as unknown as ReturnType<typeof vi.fn>).mockResolvedValue(
      jsonResponse({ token: 'tok-1', expires_at: '2026-01-01T00:00:00Z' }),
    )
    await api.auth.login('admin', 'admin', true)
    const [url, init] = lastCall()
    expect(url).toBe('/api/auth/login')
    expect(init?.method).toBe('POST')
    expect(init?.headers).not.toHaveProperty('Authorization')
    expect(JSON.parse(init!.body as string)).toMatchObject({ username: 'admin', password: 'admin', remember: true })
  })

  it('builds query strings for node listing with filters', async () => {
    setSession('t')
    ;(globalThis.fetch as unknown as ReturnType<typeof vi.fn>).mockResolvedValue(
      jsonResponse({ items: [], total: 0 }),
    )
    await api.nodes.list({ protocol: 'HTTP', status: 'healthy', page: 2, size: 10 })
    const [url] = lastCall()
    expect(url).toContain('/api/nodes?')
    expect(url).toContain('protocol=HTTP')
    expect(url).toContain('status=healthy')
    expect(url).toContain('page=2')
    expect(url).toContain('size=10')
  })

  it('uses POST + JSON body for node creation', async () => {
    setSession('t')
    ;(globalThis.fetch as unknown as ReturnType<typeof vi.fn>).mockResolvedValue(
      jsonResponse({ id: '1' }, 201),
    )
    await api.nodes.create({ name: 'n', protocol: 'HTTP', host: '1.1.1.1', port: 8080 })
    const [, init] = lastCall()
    expect(init?.method).toBe('POST')
    expect(JSON.parse(init!.body as string)).toMatchObject({ name: 'n', port: 8080 })
    expect(init?.headers).toMatchObject({ 'Content-Type': 'application/json' })
  })

  it('uploads configuration YAML verbatim instead of encoding it as a JSON string', async () => {
    const yaml = 'mode: proxy\nentry:\n  http_port: 8080\n'
    vi.mocked(fetch).mockResolvedValue(jsonResponse({ ok: true, reloadRequired: true }))
    await api.config.import(yaml)
    const [, init] = lastCall()
    expect(init.body).toBe(yaml)
    expect(init.headers).toMatchObject({ 'Content-Type': 'text/yaml; charset=utf-8' })
  })

  it('downloads distribution files through the authenticated API client', async () => {
    setSession('distribution-session')
    vi.mocked(fetch).mockResolvedValue(new Response('proxies: []\n', { headers: { 'content-type': 'text/yaml' } }))
    const text = await api.distribute.download({ count: 3, format: 'clash', sourceId: 'source-one' })
    const [url, init] = lastCall()
    expect(text).toBe('proxies: []\n')
    expect(url).toContain('sourceId=source-one')
    expect(url).toContain('format=clash')
    expect(init.headers).toMatchObject({ Authorization: 'Bearer distribution-session' })
    expect(url).not.toContain('distribution-session')
  })

  it('reports subscription token errors without ending the management session', async () => {
    setSession('management-session')
    vi.mocked(fetch).mockResolvedValue(jsonResponse({ error: 'subscription token required' }, 401))
    await expect(api.sub.download({ format: 'clash', token: 'expired-subscription' })).rejects.toMatchObject({
      status: 401, message: 'subscription token required',
    })
    const [url, init] = lastCall()
    expect(url).toContain('token=expired-subscription')
    expect(init.headers).not.toHaveProperty('Authorization')
    expect(JSON.parse(localStorage.getItem('ep_session')!).token).toBe('management-session')
    expect(window.location.assign).not.toHaveBeenCalled()
  })

  it('clears session and redirects on 401 for a protected endpoint', async () => {
    setSession('tok')
    ;(globalThis.fetch as unknown as ReturnType<typeof vi.fn>).mockResolvedValue(
      jsonResponse({ error: 'unauthorized' }, 401),
    )
    await expect(api.stats.get()).rejects.toBeInstanceOf(ApiError)
    expect(window.localStorage.getItem('ep_session')).toBeNull()
    expect((window.location as unknown as { assign: ReturnType<typeof vi.fn> }).assign).toHaveBeenCalledWith(
      '/session-expired',
    )
  })

  it('does not redirect on 401 for public endpoints', async () => {
    ;(globalThis.fetch as unknown as ReturnType<typeof vi.fn>).mockResolvedValue(
      jsonResponse({ error: 'bad password' }, 401),
    )
    await expect(api.auth.login('wrong', 'badpass', false)).rejects.toBeInstanceOf(ApiError)
    expect((window.location as unknown as { assign: ReturnType<typeof vi.fn> }).assign).not.toHaveBeenCalled()
  })

  it.each(['replacement-session', null])('ignores a stale 401 after the session becomes %s', async (nextToken) => {
    let finish!: (response: Response) => void
    setSession('old-session')
    vi.mocked(fetch).mockReturnValue(new Promise(resolve => { finish = resolve }))
    const pending = api.stats.get()
    setSession(nextToken)
    finish(jsonResponse({ error: 'expired' }, 401))
    await expect(pending).rejects.toMatchObject({ status: 401 })
    const stored = JSON.parse(window.localStorage.getItem('ep_session') || 'null')
    expect(stored?.token ?? null).toBe(nextToken)
    expect(window.location.assign).not.toHaveBeenCalled()
  })

  it('surfaces the backend error for a failed binary download', async () => {
    vi.mocked(fetch).mockResolvedValue(jsonResponse({ error: 'snapshot unavailable' }, 500))
    await expect(api.system.backup()).rejects.toMatchObject({ status: 500, message: 'snapshot unavailable' })
  })

  it('keeps enrollment validation errors within the authenticated session', async () => {
    setSession('admin-session')
    vi.mocked(fetch).mockResolvedValue(jsonResponse({ error: 'invalid 2FA code' }, 400))
    await expect(api.users.enable2FA('enrolling', '000000')).rejects.toMatchObject({ status: 400 })
    expect(JSON.parse(window.localStorage.getItem('ep_session')!).token).toBe('admin-session')
    expect(window.location.assign).not.toHaveBeenCalled()
  })

  it('wraps network errors as ApiError with status 0', async () => {
    setSession('t')
    ;(globalThis.fetch as unknown as ReturnType<typeof vi.fn>).mockRejectedValue(
      new TypeError('fetch failed'),
    )
    await expect(api.stats.get()).rejects.toMatchObject({ status: 0 })
  })

  it('encodes the node id in action paths', async () => {
    setSession('t')
    ;(globalThis.fetch as unknown as ReturnType<typeof vi.fn>).mockResolvedValue(
      jsonResponse({ id: 'a/b', status: 'blacklisted' }),
    )
    await api.nodes.blacklist('a/b')
    const [url, init] = lastCall()
    expect(url).toBe('/api/nodes/a%2Fb/blacklist')
    expect(init?.method).toBe('POST')
  })

  it('requests the clash subscription meta endpoint', async () => {
    setSession('t')
    ;(globalThis.fetch as unknown as ReturnType<typeof vi.fn>).mockResolvedValue(
      jsonResponse({ clashUrl: '/api/sub?format=clash', plainUrl: '/api/sub?format=plain', groups: [] }),
    )
    const meta = await api.sub.meta()
    const [url, init] = lastCall()
    expect(url).toBe('/api/sub/meta')
    expect(init.headers).toMatchObject({ Authorization: 'Bearer t' })
    expect(meta.clashUrl).toContain('format=clash')
  })

  it('requests groups by country', async () => {
    setSession('t')
    ;(globalThis.fetch as unknown as ReturnType<typeof vi.fn>).mockResolvedValue(
      jsonResponse([{ country: 'JP', tier: 'fast', count: 3 }]),
    )
    const groups = await api.groups.byCountry()
    const [url] = lastCall()
    expect(url).toContain('/api/groups?')
    expect(url).toContain('by=country')
    expect(groups).toHaveLength(1)
  })
})
