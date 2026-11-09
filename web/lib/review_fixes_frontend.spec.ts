import { afterEach, expect, it, vi } from 'vitest'
import { act, cleanup, renderHook, waitFor } from '@testing-library/react'
import { useFetch } from '@/hooks/use-fetch'
import { useHealthStatus } from '@/hooks/use-health'
import { api } from '@/lib/api'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  localStorage.clear()
})

// ---- R29: filters change must issue a new request ---------------------------

it('review: changed filters should issue a new request while an old request is pending', async () => {
  let finishOld!: (value: string) => void
  const old = new Promise<string>((resolve) => { finishOld = resolve })
  const fetcher = vi.fn((query: string) => query === 'old' ? old : Promise.resolve('new-result'))
  const { result, rerender } = renderHook(
    ({ query }) => useFetch(() => fetcher(query), [query]),
    { initialProps: { query: 'old' } },
  )
  expect(fetcher).toHaveBeenCalledTimes(1)
  rerender({ query: 'new' })
  await act(async () => { finishOld('old-result'); await old })
  expect(fetcher).toHaveBeenCalledTimes(2)
  expect(result.current.data).toBe('new-result')
})

// ---- R30: session revalidation must carry the bearer token ------------------

it('review: session revalidation should attach the persisted bearer token', async () => {
  localStorage.setItem('ep_session', JSON.stringify({ token: 'review-token', expiry: Date.now() + 60000 }))
  const fetcher = vi.fn().mockResolvedValue(new Response(JSON.stringify({ authenticated: true }), { headers: { 'content-type': 'application/json' } }))
  vi.stubGlobal('fetch', fetcher)
  await api.auth.session()
  expect(fetcher.mock.calls[0][1].headers).toMatchObject({ Authorization: 'Bearer review-token' })
})

it('review: session revalidation rejection should clear the rejected session', async () => {
  localStorage.setItem('ep_session', JSON.stringify({ token: 'review-token', expiry: Date.now() + 60000 }))
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(JSON.stringify({ error: 'unauthorized' }), { status: 401, headers: { 'content-type': 'application/json' } })))
  await expect(api.auth.session()).rejects.toMatchObject({ status: 401 })
  expect(localStorage.getItem('ep_session')).toBeNull()
})

// ---- R34: sidebar / login status derives from the real health query ---------

it('review: health status is online when /api/health succeeds', async () => {
  vi.stubGlobal(
    'fetch',
    vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ status: 'ok' }), { headers: { 'content-type': 'application/json' } }),
    ),
  )
  const { result } = renderHook(() => useHealthStatus())
  await waitFor(() => expect(result.current).toBe('online'))
})

it('review: health status is offline when /api/health fails', async () => {
  vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new Error('backend unreachable')))
  const { result } = renderHook(() => useHealthStatus())
  await waitFor(() => expect(result.current).toBe('offline'))
})
