import { act, cleanup, renderHook } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import type { WSTrafficEvent } from '@/lib/types'
import { useTrafficSpeed } from './use-traffic-speed'

const socket = vi.hoisted(() => ({ handler: undefined as ((event: WSTrafficEvent) => void) | undefined, off: vi.fn() }))
vi.mock('@/lib/api', () => ({ getWSClient: () => ({
  onTraffic: (handler: (event: WSTrafficEvent) => void) => { socket.handler = handler; return socket.off },
}) }))
afterEach(() => { cleanup(); vi.clearAllMocks() })

it('uses measured rates while preserving zero speed despite cumulative traffic', () => {
  const { result, unmount } = renderHook(() => useTrafficSpeed())
  expect(result.current).toEqual({})
  act(() => socket.handler?.({ upload: 100000, download: 200000, currentUploadSpeed: 20, currentDownloadSpeed: 40 }))
  expect(result.current).toEqual({ upload: 20, download: 40 })
  act(() => socket.handler?.({ upload: 100000, download: 200000, currentUploadSpeed: 0, currentDownloadSpeed: 0 }))
  expect(result.current).toEqual({ upload: 0, download: 0 })
  unmount()
  expect(socket.off).toHaveBeenCalledOnce()
})

it('leaves legacy cumulative-only events to the stats fallback', () => {
  const { result } = renderHook(() => useTrafficSpeed())
  act(() => socket.handler?.({ upload: 100000, download: 200000 }))
  expect(result.current.upload).toBeUndefined()
  expect(result.current.download).toBeUndefined()
})

it('falls back to stats when the live connection drops and accepts new samples after recovery', () => {
  const { result, unmount } = renderHook(() => useTrafficSpeed())
  act(() => socket.handler?.({ upload: 1000, download: 2000, currentUploadSpeed: 20, currentDownloadSpeed: 40 }))
  act(() => window.dispatchEvent(new Event('ws:paused')))
  expect(result.current).toEqual({})
  act(() => socket.handler?.({ upload: 1000, download: 2000, currentUploadSpeed: 0, currentDownloadSpeed: 0 }))
  expect(result.current).toEqual({ upload: 0, download: 0 })
  unmount()
  expect(socket.off).toHaveBeenCalledOnce()
})
