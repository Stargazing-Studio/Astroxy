'use client'

import { useCallback, useEffect, useRef, useState } from 'react'
import { api, ApiError, getWSClient } from '@/lib/api'
import type { CheckJobStatus, WSCheckDone } from '@/lib/types'

export function useCheckJob(callbacks: {
  onDone?: (result: WSCheckDone) => void
  onError?: (message: string) => void
} = {}, observe = false) {
  const [running, setRunning] = useState(false)
  const [progress, setProgress] = useState<WSCheckDone | null>(null)
  const [error, setError] = useState<string | null>(null)
  const callbacksRef = useRef(callbacks)
  callbacksRef.current = callbacks
  const completedJob = useRef<string | null>(null)
  const cleanupRef = useRef<(() => void) | null>(null)

  const stop = useCallback(() => {
    cleanupRef.current?.()
    cleanupRef.current = null
    setRunning(false)
  }, [])

  useEffect(() => () => { cleanupRef.current?.() }, [])

  const track = useCallback(async (request: () => Promise<{ job_id: string }>) => {
    if (cleanupRef.current) return
    setRunning(true)
    setProgress(null)
    setError(null)
    const controller = new AbortController()
    let stopped = false
    let jobID: string | undefined
    let lastDone = 0
    let timer: ReturnType<typeof setTimeout> | undefined
    const unsubs: (() => void)[] = []
    const early: CheckJobStatus[] = []
    const cleanup = () => {
      stopped = true
      controller.abort()
      clearTimeout(timer)
      unsubs.forEach((unsubscribe) => unsubscribe())
    }
    cleanupRef.current = cleanup
    const finish = (message?: string, result?: WSCheckDone) => {
      completedJob.current = result ? jobID ?? null : null
      cleanup()
      cleanupRef.current = null
      setRunning(false)
      if (message) {
        setError(message)
        callbacksRef.current.onError?.(message)
      } else if (result) {
        callbacksRef.current.onDone?.(result)
      }
    }
    const apply = (result: CheckJobStatus) => {
      if (stopped) return
      result = { ...result, done: result.done ?? 0, total: result.total ?? 0, healthy: result.healthy ?? 0, unhealthy: result.unhealthy ?? 0 }
      if (!jobID) {
        early.push(result)
        if (early.length > 20) early.shift()
        return
      }
      if (result.job_id !== jobID) return
      if (result.running && result.done < lastDone) return
      lastDone = result.done
      setProgress(result)
      if (!result.running) finish(result.err, result)
    }
    try {
      const ws = getWSClient()
      unsubs.push(ws.onCheckProgress((e) => {
        if (e.job_id) apply({ ...e, job_id: e.job_id, running: true })
      }))
      unsubs.push(ws.onCheckDone((e) => {
        if (e.job_id) apply({ ...e, job_id: e.job_id, running: false })
      }))
    } catch {
      // Polling also recovers events lost during a WebSocket reconnect.
    }
    try {
      const job = await request()
      if (stopped) return
      jobID = job.job_id
      for (const event of early) apply(event)
      let failures = 0
      const poll = async () => {
        if (stopped) return
        try {
          const result = await api.check.status(job.job_id, controller.signal)
          if (stopped) return
          failures = 0
          apply(result)
        } catch (err) {
          if (stopped) return
          failures += 1
          if ((err instanceof ApiError && err.status >= 400 && err.status < 500) || failures >= 3) {
            finish(err instanceof Error ? err.message : 'Check status unavailable')
          }
        }
        if (!stopped) timer = setTimeout(poll, 2000)
      }
      await poll()
    } catch (err) {
      if (!stopped) finish(err instanceof Error ? err.message : 'Check could not start')
    }
  }, [])

  const start = useCallback(() => track(() => api.check.start()), [track])

  useEffect(() => {
    if (!observe) return
    let stopped = false
    let timer: ReturnType<typeof setTimeout> | undefined
    const controller = new AbortController()
    const follow = (id?: string) => {
      if (!id || stopped || cleanupRef.current || completedJob.current === id) return
      void track(async () => ({ job_id: id }))
    }
    const discover = async () => {
      if (stopped) return
      if (!cleanupRef.current) {
        try {
          const active = await api.check.active(controller.signal, true)
          follow(active.job_id)
        } catch {
          // Retry discovery; an outage must not start another server job.
        }
      }
      if (!stopped) timer = setTimeout(discover, 3000)
    }
    const ws = getWSClient()
    const unsubscribe = ws.onCheckProgress(event => follow(event.job_id))
    const onStarted = (event: Event) => follow((event as CustomEvent<string>).detail)
    window.addEventListener('check:started', onStarted)
    void discover()
    return () => {
      stopped = true
      controller.abort()
      clearTimeout(timer)
      unsubscribe()
      window.removeEventListener('check:started', onStarted)
    }
  }, [observe, track])

  return { running, progress, error, start, stop }
}
