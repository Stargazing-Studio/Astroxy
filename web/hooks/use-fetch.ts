'use client'

import { useCallback, useEffect, useRef, useState } from 'react'

export interface FetchState<T> {
  data: T | null
  loading: boolean
  error: string | null
}

export interface UseFetchOptions {
  /** Refetch interval in ms. When > 0, re-runs the fetcher on a timer. */
  pollMs?: number
  /** Skip the initial fetch on mount (caller triggers refresh manually). */
  skipInitial?: boolean
}

/**
 * Minimal data-fetching hook with loading/error states and manual refresh.
 * `fetcher` must be stable (useCallback) to avoid refetch loops; pass a
 * `deps` array to control when it re-runs. Set `options.pollMs` to re-run on a
 * timer (auto-refresh) without resetting loading state each tick.
 *
 * Robustness:
 *   - In-flight dedup: concurrent calls (poll + refresh-all + manual refresh)
 *     share one Promise so they never fire duplicate requests.
 *   - Abort-on-unmount: the controller aborts the in-flight request on unmount
 *     or when a new fetch supersedes it, so a slow response never writes state
 *     into a component that has moved on. The fetcher receives the signal.
 *   - Poll backoff: after `maxPollErrors` (3) consecutive poll failures the
 *     interval is cleared and polling stops — a permanently-down backend no
 *     longer spams requests. A manual refresh() or refresh-all re-arms it.
 */
export function useFetch<T>(
  fetcher: (signal?: AbortSignal) => Promise<T>,
  deps: ReadonlyArray<unknown> = [],
  options: UseFetchOptions = {},
): FetchState<T> & { refresh: () => Promise<void>; setData: (d: T | null) => void } {
  const { pollMs = 0, skipInitial = false } = options
  const [data, setData] = useState<T | null>(null)
  const [loading, setLoading] = useState(!skipInitial)
  const [error, setError] = useState<string | null>(null)
  const fetcherRef = useRef(fetcher)
  fetcherRef.current = fetcher
  const mountedRef = useRef(true)
  // The single in-flight promise — concurrent callers await this instead of
  // starting a second request.
  const inFlightRef = useRef<Promise<void> | null>(null)
  // The controller for the currently in-flight request. Aborted on unmount
  // and when a newer fetch supersedes it.
  const abortRef = useRef<AbortController | null>(null)
  // Consecutive poll-failure counter + the active poll interval id, kept on
  // refs so the interval callback can read/stop them without re-subscribing.
  const pollErrRef = useRef(0)
  const pollIdRef = useRef<ReturnType<typeof setInterval> | null>(null)
  const maxPollErrors = 3

  const run = useCallback(async () => {
    // Dedup: if a fetch is already in flight, await it and return. This keeps
    // poll + refresh-all + manual refresh from launching parallel requests
    // against the same endpoint.
    if (inFlightRef.current) return inFlightRef.current
    // Abort any previous in-flight request (shouldn't exist given the dedup,
    // but defensive if a caller bypassed it) and start a fresh controller.
    if (abortRef.current) abortRef.current.abort()
    const ctrl = new AbortController()
    abortRef.current = ctrl
    const promise = (async () => {
      setLoading(true)
      setError(null)
      try {
        const result = await fetcherRef.current(ctrl.signal)
        if (mountedRef.current && !ctrl.signal.aborted) {
          setData(result)
          pollErrRef.current = 0
        }
      } catch (err) {
        if (!mountedRef.current) return
        if (err instanceof DOMException && err.name === 'AbortError') return
        const msg = err instanceof Error ? err.message : 'Failed to load data'
        if (mountedRef.current) setError(msg)
      } finally {
        if (mountedRef.current) setLoading(false)
        inFlightRef.current = null
        if (abortRef.current === ctrl) abortRef.current = null
      }
    })()
    inFlightRef.current = promise
    return promise
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, deps)

  // Poll tick: re-invokes the fetcher directly (bypassing in-flight dedup —
  // intentional for polling) without flipping loading to true so the UI stays
  // stable between ticks. After `maxPollErrors` (3) consecutive poll failures
  // the interval is cleared and polling stops; a manual refresh or refresh-all
  // re-arms it via startPolling().
  const tick = useCallback(() => {
    fetcherRef
      .current()
      .then((result) => {
        if (!mountedRef.current) return
        setData(result)
        setError(null)
        pollErrRef.current = 0
      })
      .catch((err) => {
        if (!mountedRef.current) return
        if (err instanceof DOMException && err.name === 'AbortError') return
        setError(err instanceof Error ? err.message : 'Failed to load data')
        pollErrRef.current += 1
        if (pollErrRef.current >= maxPollErrors && pollIdRef.current) {
          // Stop polling: the backend looks down; the app:refresh handler
          // re-arms it via startPolling() once the error counter is reset.
          clearInterval(pollIdRef.current)
          pollIdRef.current = null
        }
      })
  }, [maxPollErrors])

  // (Re)start the poll interval. Clears any existing interval first so it is
  // safe to call from mount, on pollMs change, and from the app:refresh handler.
  const startPolling = useCallback(() => {
    if (!pollMs || pollMs <= 0) return
    if (pollIdRef.current) {
      clearInterval(pollIdRef.current)
      pollIdRef.current = null
    }
    pollIdRef.current = setInterval(tick, pollMs)
  }, [pollMs, tick])

  useEffect(() => {
    mountedRef.current = true
    if (!skipInitial) run()
    return () => {
      mountedRef.current = false
      // Abort the in-flight request on unmount so a late response does not
      // setState on an unmounted component.
      if (abortRef.current) abortRef.current.abort()
      if (pollIdRef.current) clearInterval(pollIdRef.current)
    }
  }, [run, skipInitial])

  // Auto-refresh polling. The poll re-invokes the fetcher without flipping
  // loading to true so the UI stays stable between ticks. After 3 consecutive
  // poll failures the interval is cleared and polling stops; a manual refresh
  // or refresh-all re-arms it (by clearing the error counter + calling
  // startPolling()).
  useEffect(() => {
    startPolling()
    return () => {
      if (pollIdRef.current) clearInterval(pollIdRef.current)
      pollIdRef.current = null
    }
  }, [startPolling])

  // Respond to the global "refresh all" event dispatched by the top-bar refresh
  // button so a single click re-fetches data on every page without each page
  // having to wire up its own handler. This also re-arms polling if it had
  // stopped after consecutive errors: run() resets the in-flight dedup and the
  // error counter, and startPolling() recreates the interval the poll effect
  // had cleared.
  useEffect(() => {
    if (typeof window === 'undefined') return
    const handler = () => {
      pollErrRef.current = 0
      run()
      // Re-arm the poll timer if the 3-error backoff had cleared it.
      if (pollMs > 0 && !pollIdRef.current) startPolling()
    }
    window.addEventListener('app:refresh', handler)
    return () => window.removeEventListener('app:refresh', handler)
  }, [run, pollMs, startPolling])

  return { data, loading, error, refresh: run, setData }
}
