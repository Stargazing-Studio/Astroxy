import { act, cleanup, renderHook } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { useFetch } from '@/hooks/use-fetch'

afterEach(() => {
  cleanup()
  vi.useRealTimers()
})

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((done) => { resolve = done })
  return { promise, resolve }
}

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
  const stoppedAt = fetcher.mock.calls.length
  await act(async () => { await vi.advanceTimersByTimeAsync(400) })
  expect(fetcher).toHaveBeenCalledTimes(stoppedAt)
  fetcher.mockResolvedValue('recovered')
  await act(async () => { await result.current.refresh() })
  await act(async () => { await vi.advanceTimersByTimeAsync(200) })
  expect(fetcher.mock.calls.length).toBeGreaterThan(stoppedAt + 1)
  expect(result.current.data).toBe('recovered')
})
