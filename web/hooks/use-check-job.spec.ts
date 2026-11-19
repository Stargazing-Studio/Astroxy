import { act, cleanup, renderHook } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { api, ApiError } from '@/lib/api'
import { useCheckJob } from '@/hooks/use-check-job'
import type { WSCheckDone, WSCheckProgress } from '@/lib/types'

const listeners = vi.hoisted(() => ({
  progress: new Set<(e: WSCheckProgress) => void>(),
  done: new Set<(e: WSCheckDone) => void>(),
}))

vi.mock('@/lib/api', () => ({
  ApiError: class ApiError extends Error { status = 404 },
  api: { check: { start: vi.fn(), status: vi.fn(), active: vi.fn() } },
  getWSClient: () => ({
    onCheckProgress: (h: (e: WSCheckProgress) => void) => {
      listeners.progress.add(h)
      return () => listeners.progress.delete(h)
    },
    onCheckDone: (h: (e: WSCheckDone) => void) => {
      listeners.done.add(h)
      return () => listeners.done.delete(h)
    },
  }),
}))

const running = { job_id: 'job', running: true, total: 10, done: 2, healthy: 1, unhealthy: 1 }

beforeEach(() => {
  vi.useFakeTimers()
  vi.clearAllMocks()
  vi.mocked(api.check.start).mockResolvedValue({ job_id: 'job' })
  vi.mocked(api.check.status).mockResolvedValue(running)
  vi.mocked(api.check.active).mockResolvedValue({})
})

afterEach(() => {
  cleanup()
  listeners.progress.clear()
  listeners.done.clear()
  vi.useRealTimers()
})

it('recovers a finished job through polling when no WebSocket event arrives', async () => {
  const onDone = vi.fn()
  const { result } = renderHook(() => useCheckJob({ onDone }))
  await act(async () => { await result.current.start() })
  expect(result.current.running).toBe(true)
  expect(api.check.status).toHaveBeenCalledWith('job', expect.any(AbortSignal))
  vi.mocked(api.check.status).mockResolvedValue({ ...running, running: false, done: 10, healthy: 7, unhealthy: 3 })
  await act(async () => { await vi.advanceTimersByTimeAsync(2000) })
  expect(result.current.running).toBe(false)
  expect(result.current.progress).toMatchObject({ done: 10, healthy: 7 })
  expect(onDone).toHaveBeenCalledTimes(1)
  expect(listeners.done.size).toBe(0)
})

it('keeps terminal errors and ignores other job IDs', async () => {
  const onDone = vi.fn(), onError = vi.fn()
  const { result } = renderHook(() => useCheckJob({ onDone, onError }))
  await act(async () => { await result.current.start() })
  act(() => listeners.done.forEach((h) => h({ ...running, job_id: 'other', err: 'unrelated' })))
  expect(result.current.running).toBe(true)
  act(() => listeners.done.forEach((h) => h({ ...running, err: 'disk full' })))
  expect(result.current.error).toBe('disk full')
  expect(result.current.running).toBe(false)
  expect(onError).toHaveBeenCalledWith('disk full')
  expect(onDone).not.toHaveBeenCalled()
})

it('handles a zero-node job that completes before the start response', async () => {
  let resolve!: (value: { job_id: string }) => void
  vi.mocked(api.check.start).mockReturnValue(new Promise((done) => { resolve = done }))
  const onDone = vi.fn()
  const { result } = renderHook(() => useCheckJob({ onDone }))
  let start!: Promise<void>
  act(() => { start = result.current.start() })
  act(() => listeners.done.forEach((h) => h({ job_id: 'job' } as WSCheckDone)))
  await act(async () => { resolve({ job_id: 'job' }); await start })
  expect(result.current.running).toBe(false)
  expect(result.current.progress).toMatchObject({ total: 0, done: 0, healthy: 0, unhealthy: 0 })
  expect(onDone).toHaveBeenCalledTimes(1)
  expect(api.check.status).not.toHaveBeenCalled()
})

it('polls sequentially and removes listeners and pending reads on unmount', async () => {
  let resolve!: (value: typeof running) => void
  vi.mocked(api.check.status).mockReturnValue(new Promise((done) => { resolve = done }))
  const { result, unmount } = renderHook(() => useCheckJob())
  let start!: Promise<void>
  act(() => { start = result.current.start() })
  await act(async () => { await Promise.resolve() })
  await act(async () => { await vi.advanceTimersByTimeAsync(10000) })
  expect(api.check.status).toHaveBeenCalledTimes(1)
  const signal = vi.mocked(api.check.status).mock.calls[0][1]
  unmount()
  expect(signal?.aborted).toBe(true)
  expect(listeners.done.size).toBe(0)
  await act(async () => { resolve(running); await start })
  expect(vi.getTimerCount()).toBe(0)
})

it('does not replace newer WebSocket progress with an older poll response', async () => {
  let resolve!: (value: typeof running) => void
  vi.mocked(api.check.status).mockReturnValue(new Promise((done) => { resolve = done }))
  const { result } = renderHook(() => useCheckJob())
  let start!: Promise<void>
  act(() => { start = result.current.start() })
  await act(async () => { await Promise.resolve() })
  act(() => listeners.progress.forEach((h) => h({ ...running, done: 5 })))
  await act(async () => { resolve(running); await start })
  expect(result.current.progress?.done).toBe(5)
})

it('recovers a transient network poll error without discarding job progress', async () => {
  const onError = vi.fn()
  const networkError = new ApiError('network unavailable', 0)
  networkError.status = 0
  vi.mocked(api.check.status).mockRejectedValueOnce(networkError).mockResolvedValueOnce(running)
  const { result } = renderHook(() => useCheckJob({ onError }))
  await act(async () => { await result.current.start() })
  expect(result.current.running).toBe(true)
  expect(onError).not.toHaveBeenCalled()
  await act(async () => { await vi.advanceTimersByTimeAsync(2000) })
  expect(result.current.progress?.done).toBe(2)
})

it('reports repeated network failure after three polls', async () => {
  const onError = vi.fn()
  const error = new ApiError('network unavailable', 0)
  error.status = 0
  vi.mocked(api.check.status).mockRejectedValue(error)
  const { result } = renderHook(() => useCheckJob({ onError }))
  await act(async () => { await result.current.start() })
  await act(async () => { await vi.advanceTimersByTimeAsync(4000) })
  expect(api.check.status).toHaveBeenCalledTimes(3)
  expect(result.current.running).toBe(false)
  expect(onError).toHaveBeenCalledWith('network unavailable')
})

it('attaches to a startup job on mount without posting another check', async () => {
  vi.mocked(api.check.active).mockResolvedValue(running)
  const { result } = renderHook(() => useCheckJob({}, true))
  await act(async () => {})
  expect(result.current.running).toBe(true)
  expect(result.current.progress?.done).toBe(2)
  expect(api.check.start).not.toHaveBeenCalled()
  expect(api.check.active).toHaveBeenCalledWith(expect.any(AbortSignal), true)
})

it('recovers a completed job on reload without repeatedly completing it', async () => {
  vi.mocked(api.check.active).mockResolvedValue(running)
  vi.mocked(api.check.status).mockResolvedValue({ ...running, running: false, done: 10 })
  const onDone = vi.fn()
  const { result } = renderHook(() => useCheckJob({ onDone }, true))
  await act(async () => {})
  expect(result.current.running).toBe(false)
  expect(result.current.progress?.done).toBe(10)
  await act(async () => { await vi.advanceTimersByTimeAsync(6000) })
  expect(onDone).toHaveBeenCalledOnce()
  expect(api.check.start).not.toHaveBeenCalled()
})

it('discovers scheduled jobs after an idle page and resumes after temporary polling failure', async () => {
  const { result } = renderHook(() => useCheckJob({}, true))
  await act(async () => {})
  expect(result.current.running).toBe(false)
  vi.mocked(api.check.active).mockResolvedValue(running)
  await act(async () => { await vi.advanceTimersByTimeAsync(3000) })
  expect(result.current.running).toBe(true)
  vi.mocked(api.check.status).mockRejectedValue(Object.assign(new Error('offline'), { status: 0 }))
  await act(async () => { await vi.advanceTimersByTimeAsync(6000) })
  vi.mocked(api.check.status).mockResolvedValue({ ...running, done: 5 })
  await act(async () => { await vi.advanceTimersByTimeAsync(5000) })
  expect(result.current.running).toBe(true)
  expect(result.current.progress?.done).toBe(5)
  expect(api.check.start).not.toHaveBeenCalled()
})
