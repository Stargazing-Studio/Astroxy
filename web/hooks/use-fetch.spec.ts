import { act, cleanup, renderHook } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { refreshPage } from '@/lib/page-refresh'
import { useFetch } from '@/hooks/use-fetch'

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.restoreAllMocks()
})

it('pauses hidden-page polls and refreshes when the page becomes visible', async () => {
  vi.useFakeTimers()
  let visibility: DocumentVisibilityState = 'visible'
  vi.spyOn(document, 'visibilityState', 'get').mockImplementation(() => visibility)
  const fetcher = vi.fn().mockResolvedValue('loaded')
  renderHook(() => useFetch(fetcher, [], { pollMs: 100 }))
  await act(async () => { await Promise.resolve() })
  await act(async () => { visibility = 'hidden'; document.dispatchEvent(new Event('visibilitychange')); await vi.advanceTimersByTimeAsync(500) })
  expect(fetcher).toHaveBeenCalledTimes(1)
  await act(async () => { visibility = 'visible'; document.dispatchEvent(new Event('visibilitychange')) })
  expect(fetcher).toHaveBeenCalledTimes(2)
  await act(async () => { await vi.advanceTimersByTimeAsync(100) })
  expect(fetcher).toHaveBeenCalledTimes(3)
})

it('does not poll disabled resources until enabled', async () => {
  vi.useFakeTimers()
  const fetcher = vi.fn().mockResolvedValue('loaded')
  const { rerender } = renderHook(({ disabled }) => useFetch(fetcher, [], { pollMs: 100, skipInitial: disabled }), { initialProps: { disabled: true } })
  await act(async () => { await vi.advanceTimersByTimeAsync(500) })
  expect(fetcher).not.toHaveBeenCalled()
  rerender({ disabled: false })
  await act(async () => { await Promise.resolve() })
  expect(fetcher).toHaveBeenCalledTimes(1)
})

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((done) => { resolve = done })
  return { promise, resolve }
}

it('changes polling cadence without clearing data or restarting an in-flight request', async () => {
  vi.useFakeTimers()
  const pending = deferred<string>()
  const fetcher = vi.fn().mockResolvedValueOnce('initial').mockReturnValueOnce(pending.promise).mockResolvedValue('next')
  const { result, rerender } = renderHook(({ interval }) => useFetch(fetcher, [], { pollMs: interval }), { initialProps: { interval: 100 } })
  await act(async () => { await Promise.resolve() })
  await act(async () => { await vi.advanceTimersByTimeAsync(100) })
  const signal = fetcher.mock.calls[1][0] as AbortSignal
  rerender({ interval: 1000 })
  expect(result.current.data).toBe('initial')
  expect(signal.aborted).toBe(false)
  expect(fetcher).toHaveBeenCalledTimes(2)
  await act(async () => { pending.resolve('polled'); await pending.promise })
  await act(async () => { await vi.advanceTimersByTimeAsync(999) })
  expect(result.current.data).toBe('polled')
  expect(fetcher).toHaveBeenCalledTimes(2)
  await act(async () => { await vi.advanceTimersByTimeAsync(1) })
  expect(fetcher).toHaveBeenCalledTimes(3)
})

it('keeps polling after the query changes at the same cadence', async () => {
  vi.useFakeTimers()
  const fetcher = vi.fn().mockResolvedValue('loaded')
  const { rerender } = renderHook(({ query }) => useFetch(fetcher, [query], { pollMs: 100 }), { initialProps: { query: 'a' } })
  await act(async () => { await Promise.resolve() })
  rerender({ query: 'b' })
  await act(async () => { await Promise.resolve() })
  expect(fetcher).toHaveBeenCalledTimes(2)
  await act(async () => { await vi.advanceTimersByTimeAsync(100) })
  expect(fetcher).toHaveBeenCalledTimes(3)
})

it('does not overlap polls while the initial request is still pending', async () => {
  vi.useFakeTimers()
  const initial = deferred<string>()
  const fetcher = vi.fn(() => initial.promise)
  renderHook(() => useFetch(fetcher, [], { pollMs: 100 }))
  await act(async () => { await vi.advanceTimersByTimeAsync(500) })
  expect(fetcher).toHaveBeenCalledTimes(1)
  await act(async () => { initial.resolve('loaded'); await initial.promise })
})

it('manual refresh supersedes an in-flight poll and ignores its late result', async () => {
  vi.useFakeTimers()
  const poll = deferred<string>()
  const fetcher = vi.fn().mockResolvedValueOnce('initial').mockReturnValueOnce(poll.promise).mockResolvedValueOnce('after-mutation')
  const { result } = renderHook(() => useFetch(fetcher, [], { pollMs: 100 }))
  await act(async () => { await Promise.resolve() })
  await act(async () => { await vi.advanceTimersByTimeAsync(100) })
  const pollSignal = fetcher.mock.calls[1][0] as AbortSignal
  await act(async () => { await result.current.refresh() })
  await act(async () => { poll.resolve('before-mutation'); await poll.promise })
  expect(pollSignal.aborted).toBe(true)
  expect(result.current.data).toBe('after-mutation')
})

it('manual retry restarts polling after repeated failures', async () => {
  vi.useFakeTimers()
  const fetcher = vi.fn().mockRejectedValue(new Error('offline'))
  const { result } = renderHook(() => useFetch(fetcher, [], { pollMs: 100 }))
  await act(async () => { await vi.advanceTimersByTimeAsync(500) })
  expect(result.current.pollPaused).toBe(true)
  const stoppedAt = fetcher.mock.calls.length
  await act(async () => { await vi.advanceTimersByTimeAsync(400) })
  expect(fetcher).toHaveBeenCalledTimes(stoppedAt)
  fetcher.mockResolvedValue('recovered')
  await act(async () => { await result.current.refresh() })
  await act(async () => { await vi.advanceTimersByTimeAsync(200) })
  expect(fetcher.mock.calls.length).toBeGreaterThan(stoppedAt + 1)
  expect(result.current.data).toBe('recovered')
  expect(result.current.pollPaused).toBe(false)
})


it('global refresh awaits reads, reports partial failure, and retains prior data', async () => {
  const pending = deferred<string>()
  const successful = vi.fn().mockResolvedValueOnce('before').mockReturnValueOnce(pending.promise)
  const failed = vi.fn().mockResolvedValueOnce('keep').mockRejectedValueOnce(new Error('offline'))
  const { result } = renderHook(() => ({ a: useFetch(successful), b: useFetch(failed) }))
  await act(async () => { await Promise.resolve() })
  const previousTime = result.current.b.updatedAt
  let finished = false
  let refresh!: ReturnType<typeof refreshPage>
  await act(async () => { refresh = refreshPage(); void refresh.then(() => { finished = true }) })
  expect(finished).toBe(false)
  await act(async () => { pending.resolve('after'); await refresh })
  expect(await refresh).toEqual({ total: 2, succeeded: 1, failed: 1 })
  expect(result.current.a.data).toBe('after')
  expect(result.current.b.data).toBe('keep')
  expect(result.current.b.updatedAt).toBe(previousTime)
  expect(result.current.b.error).toBe('offline')
})
