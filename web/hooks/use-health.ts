'use client'

import { useSyncExternalStore } from 'react'
import { api } from '@/lib/api'

// Single app-wide source of truth for backend connectivity. 'connecting' is the
// state before the first health response lands; 'online' / 'offline' reflect the
// most recent real /api/health result. Every status indicator (top bar, sidebar,
// login page, diagnostics) subscribes to this store, so they can never
// contradict each other — and, because the poll lives here rather than in each
// consumer, the app issues exactly one /api/health request per interval no
// matter how many components (or how many copies of the sidebar) are mounted.
export type HealthStatus = 'connecting' | 'online' | 'offline'

const POLL_MS = 15000

let status: HealthStatus = 'connecting'
let timer: ReturnType<typeof setInterval> | null = null
// The store is only "live" while something is subscribed: the first subscriber
// starts the poll, the last one stops it.
const listeners = new Set<() => void>()

function emit(): void {
  for (const listener of listeners) listener()
}

function setStatus(next: HealthStatus): void {
  if (next === status) return
  status = next
  emit()
}

async function check(): Promise<void> {
  try {
    await api.system.health()
    setStatus('online')
  } catch {
    setStatus('offline')
  }
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener)
  if (listeners.size === 1) {
    check()
    timer = setInterval(check, POLL_MS)
  }
  return () => {
    listeners.delete(listener)
    if (listeners.size === 0 && timer) {
      clearInterval(timer)
      timer = null
    }
  }
}

function getSnapshot(): HealthStatus {
  return status
}

/** Current backend connectivity, shared app-wide (one poll for the whole app). */
export function useHealthStatus(): HealthStatus {
  return useSyncExternalStore(subscribe, getSnapshot, getSnapshot)
}
