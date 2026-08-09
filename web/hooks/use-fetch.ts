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
 */
export function useFetch<T>(
  fetcher: () => Promise<T>,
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

  const run = useCallback(async () => {
    setLoading(true)
    setError(null)
    try {
      const result = await fetcherRef.current()
      if (mountedRef.current) setData(result)
    } catch (err) {
      if (!mountedRef.current) return
      if (err instanceof DOMException && err.name === 'AbortError') return
      const msg = err instanceof Error ? err.message : 'Failed to load data'
      setError(msg)
    } finally {
      if (mountedRef.current) setLoading(false)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, deps)

  useEffect(() => {
    mountedRef.current = true
    if (!skipInitial) run()
    return () => {
      mountedRef.current = false
    }
  }, [run, skipInitial])

  // Auto-refresh polling. The poll re-invokes the fetcher without flipping
  // loading to true so the UI stays stable between ticks.
  useEffect(() => {
    if (!pollMs || pollMs <= 0) return
    const id = setInterval(() => {
      fetcherRef
        .current()
        .then((result) => {
          if (mountedRef.current) setData(result)
        })
        .catch((err) => {
          if (!mountedRef.current) return
          if (err instanceof DOMException && err.name === 'AbortError') return
          setError(err instanceof Error ? err.message : 'Failed to load data')
        })
    }, pollMs)
    return () => clearInterval(id)
  }, [pollMs])

  // Respond to the global "refresh all" event dispatched by the top-bar refresh
  // button so a single click re-fetches data on every page without each page
  // having to wire up its own handler.
  useEffect(() => {
    if (typeof window === 'undefined') return
    const handler = () => {
      fetcherRef
        .current()
        .then((result) => {
          if (mountedRef.current) setData(result)
        })
        .catch((err) => {
          if (!mountedRef.current) return
          if (err instanceof DOMException && err.name === 'AbortError') return
          setError(err instanceof Error ? err.message : 'Failed to load data')
        })
    }
    window.addEventListener('app:refresh', handler)
    return () => window.removeEventListener('app:refresh', handler)
  }, [])

  return { data, loading, error, refresh: run, setData }
}
