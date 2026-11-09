'use client'

import { useCallback, useEffect, useRef, useState } from 'react'

export interface FetchState<T> {
  data: T | null
  loading: boolean
  error: string | null
}

export interface UseFetchOptions {
  pollMs?: number
  skipInitial?: boolean
}

// Polls share pending reads; explicit refresh supersedes pre-mutation requests.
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
  const mountedRef = useRef(false)
  const requestRef = useRef<{ controller: AbortController; promise: Promise<void> } | null>(null)
  const pollErrors = useRef(0)
  const pollTimer = useRef<ReturnType<typeof setInterval> | null>(null)

  const stopPolling = useCallback(() => {
    if (pollTimer.current) clearInterval(pollTimer.current)
    pollTimer.current = null
  }, [])

  const run = useCallback((foreground: boolean) => {
    if (!mountedRef.current) return Promise.resolve()
    if (!foreground && requestRef.current) return requestRef.current.promise
    requestRef.current?.controller.abort()
    const controller = new AbortController()
    if (foreground) {
      setLoading(true)
      setError(null)
    }
    let pending: Promise<T>
    try {
      pending = fetcherRef.current(controller.signal)
    } catch (err) {
      pending = Promise.reject(err)
    }
    const promise = (async () => {
      try {
        const result = await pending
        if (!mountedRef.current || controller.signal.aborted) return
        setData(result)
        setError(null)
        pollErrors.current = 0
      } catch (err) {
        if (!mountedRef.current || controller.signal.aborted) return
        setError(err instanceof Error ? err.message : 'Failed to load data')
        pollErrors.current += 1
        if (pollErrors.current >= 3) stopPolling()
      } finally {
        if (requestRef.current?.controller === controller) {
          requestRef.current = null
          if (mountedRef.current) setLoading(false)
        }
      }
    })()
    requestRef.current = { controller, promise }
    return promise
  }, [stopPolling])

  const startPolling = useCallback(() => {
    stopPolling()
    if (pollMs > 0) pollTimer.current = setInterval(() => { void run(false) }, pollMs)
  }, [pollMs, run, stopPolling])

  const refresh = useCallback(() => {
    pollErrors.current = 0
    startPolling()
    return run(true)
  }, [run, startPolling])

  useEffect(() => {
    mountedRef.current = true
    pollErrors.current = 0
    setData(null)
    setError(null)
    setLoading(!skipInitial)
    if (!skipInitial) void run(true)
    startPolling()
    return () => {
      mountedRef.current = false
      requestRef.current?.controller.abort()
      requestRef.current = null
      stopPolling()
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [...deps, run, skipInitial, startPolling, stopPolling])

  useEffect(() => {
    const handler = () => { void refresh() }
    window.addEventListener('app:refresh', handler)
    return () => window.removeEventListener('app:refresh', handler)
  }, [refresh])

  return { data, loading, error, refresh, setData }
}
