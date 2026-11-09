import { afterEach, beforeEach, expect, it, vi } from 'vitest'

class Socket {
  static OPEN = 1
  static CONNECTING = 0
  static instances: Socket[] = []
  readyState = 0
  onclose: ((event?: { code: number }) => void) | null = null
  onopen: (() => void) | null = null
  onmessage: ((event: { data: string }) => void) | null = null
  onerror: (() => void) | null = null
  constructor(public url: string) { Socket.instances.push(this) }
  close() {}
}

let disconnect: (() => void) | undefined

beforeEach(() => {
  vi.resetModules()
  Socket.instances = []
  vi.stubGlobal('WebSocket', Socket)
  localStorage.clear()
})

afterEach(() => {
  disconnect?.()
  disconnect = undefined
  vi.unstubAllEnvs()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

it.each([4001, 4003, 1013])('refreshes identity after an established connection closes with %d', async (code) => {
  localStorage.setItem('ep_session', JSON.stringify({ token: 'valid-token', expiry: Date.now() + 60000 }))
  const { WSClient } = await import('@/lib/api')
  const client = new WSClient()
  client.onAuthStale = vi.fn()
  disconnect = client.subscribe(() => {})
  const socket = Socket.instances[0]
  socket.readyState = Socket.OPEN
  socket.onopen?.()
  socket.onclose?.({ code })
  expect(client.onAuthStale).toHaveBeenCalledOnce()
})

it('replaces the connection when another tab signs in and closes it on logout', async () => {
  vi.useFakeTimers()
  localStorage.setItem('ep_session', JSON.stringify({ token: 'first', expiry: Date.now() + 60000 }))
  const { WSClient } = await import('@/lib/api')
  const client = new WSClient()
  const handler = vi.fn()
  disconnect = client.subscribe(handler)
  const oldMessage = Socket.instances[0].onmessage
  localStorage.setItem('ep_session', JSON.stringify({ token: 'second', expiry: Date.now() + 60000 }))
  client.syncSession()
  expect(Socket.instances).toHaveLength(2)
  expect(Socket.instances[1].url).toContain('token=second')
  oldMessage?.({ data: JSON.stringify({ type: 'log', message: 'old' }) })
  expect(handler).not.toHaveBeenCalled()
  localStorage.removeItem('ep_session')
  client.syncSession()
  expect(Socket.instances[1].onmessage).toBeNull()
  await vi.advanceTimersByTimeAsync(30000)
  expect(Socket.instances).toHaveLength(2)
})

it('refreshes identity when a temporary failure recovers', async () => {
  vi.useFakeTimers()
  localStorage.setItem('ep_session', JSON.stringify({ token: 'first', expiry: Date.now() + 60000 }))
  const { WSClient } = await import('@/lib/api')
  const client = new WSClient()
  client.onAuthStale = vi.fn()
  disconnect = client.subscribe(() => {})
  Socket.instances[0].onopen?.()
  Socket.instances[0].onclose?.({ code: 1013 })
  await vi.advanceTimersByTimeAsync(1000)
  expect(Socket.instances).toHaveLength(2)
  Socket.instances[1].onopen?.()
  expect(client.onAuthStale).toHaveBeenCalledTimes(2)
})

it('allows manual recovery after automatic reconnects are exhausted', async () => {
  vi.useFakeTimers()
  localStorage.setItem('ep_session', JSON.stringify({ token: 'test-session', expiry: Date.now() + 600000 }))
  const { WSClient } = await import('@/lib/api')
  const client = new WSClient()
  client.onDisconnect = vi.fn()
  client.onAuthStale = vi.fn()
  disconnect = client.subscribe(() => {})
  for (let i = 0; i <= 20; i += 1) {
    Socket.instances.at(-1)?.onclose?.({ code: 1006 })
    await vi.advanceTimersByTimeAsync(15000)
  }
  expect(client.onDisconnect).toHaveBeenCalledOnce()
  expect(Socket.instances).toHaveLength(21)
  client.retry()
  expect(Socket.instances).toHaveLength(22)
  vi.mocked(client.onAuthStale).mockClear()
  Socket.instances[21].readyState = Socket.OPEN
  Socket.instances[21].onopen?.()
  expect(client.onAuthStale).toHaveBeenCalledOnce()
  client.retry()
  expect(Socket.instances).toHaveLength(22)
})

it('pauses live data on connection loss and on intentional disconnect', async () => {
  const { WSClient } = await import('@/lib/api')
  const client = new WSClient()
  client.onPause = vi.fn()
  disconnect = client.subscribe(() => {})
  Socket.instances[0].onclose?.({ code: 1006 })
  expect(client.onPause).toHaveBeenCalledOnce()
  client.connect()
  client.disconnect()
  expect(client.onPause).toHaveBeenCalledTimes(2)
})

it('ignores callbacks from an old socket after reconnecting', async () => {
  const { WSClient } = await import('@/lib/api')
  const client = new WSClient()
  const handler = vi.fn()
  client.subscribe(handler)
  const old = Socket.instances[0]
  const lateMessage = old.onmessage
  const lateClose = old.onclose
  client.disconnect()
  client.connect()
  disconnect = () => client.disconnect()
  lateMessage?.({ data: JSON.stringify({ type: 'log', message: 'old' }) })
  lateClose?.({ code: 4001 })
  client.connect()
  expect(handler).not.toHaveBeenCalled()
  expect(Socket.instances).toHaveLength(2)
})

it.each([
  ['', `ws://${window.location.host}/api/ws`],
  ['/api/', `ws://${window.location.host}/api/ws`],
  ['http://backend.test:8090/api', 'ws://backend.test:8090/api/ws'],
  ['https://backend.test/control/api/', 'wss://backend.test/control/api/ws'],
])('builds a WebSocket URL from API base %s', async (base, expected) => {
  vi.stubEnv('NEXT_PUBLIC_API_BASE', base)
  const { WSClient } = await import('@/lib/api')
  const client = new WSClient()
  disconnect = () => client.disconnect()
  client.connect()
  expect(Socket.instances[0].url).toBe(expected)
})

it.each([200, 503, 401])('revalidates a failed upgrade through REST (%d)', async (status) => {
  vi.stubEnv('NEXT_PUBLIC_API_BASE', '/api')
  localStorage.setItem('ep_session', JSON.stringify({ token: 'valid-token', expiry: Date.now() + 60000 }))
  const fetcher = vi.fn().mockResolvedValue(new Response(JSON.stringify({ authenticated: status === 200 }), {
    status, headers: { 'content-type': 'application/json' },
  }))
  vi.stubGlobal('fetch', fetcher)
  const { getWSClient } = await import('@/lib/api')
  disconnect = getWSClient().subscribe(() => {})
  Socket.instances[0].onclose?.()
  await vi.waitFor(() => expect(fetcher).toHaveBeenCalledOnce())
  await Promise.resolve()
  if (status === 401) expect(localStorage.getItem('ep_session')).toBeNull()
  else expect(localStorage.getItem('ep_session')).toContain('valid-token')
})

it.each(['fetch.start', 'fetch.done', 'fetch.error'] as const)('preserves the %s event type even when count is absent', async (type) => {
  const { WSClient } = await import('@/lib/api')
  const client = new WSClient()
  const listener = vi.fn()
  client.onFetch(listener)
  disconnect = () => client.disconnect()
  const payload = { type, source: 'same', sourceId: 'source-one', job_id: 'job' }
  Socket.instances[0].onmessage?.({ data: JSON.stringify(payload) })
  expect(listener).toHaveBeenCalledWith(payload, type)
})
