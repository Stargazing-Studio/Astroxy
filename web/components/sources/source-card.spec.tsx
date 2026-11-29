import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { I18nProvider } from '@/lib/i18n'
import { api } from '@/lib/api'
import { SourceCard } from './source-card'
import type { Source, WSFetchDone, WSFetchStart, WSFetchError } from '@/lib/types'

type FetchHandler = (event: WSFetchDone | WSFetchStart | WSFetchError, type: 'fetch.start' | 'fetch.done' | 'fetch.error') => void
const sockets = vi.hoisted(() => ({ handlers: new Set<FetchHandler>() }))

vi.mock('@/lib/api', () => ({
  ApiError: class extends Error {},
  api: { sources: { refresh: vi.fn(), remove: vi.fn() } },
  getWSClient: () => ({
    onFetch(handler: FetchHandler) {
      sockets.handlers.add(handler)
      return () => sockets.handlers.delete(handler)
    },
  }),
}))
vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))

const source: Source = { id: 'one', name: 'Same source', url: 'https://example.com/list', status: 'active', enabled: true, nodeCount: 0, quality: 'unknown' }

it('keeps a viewer source card readable and prevents refresh requests', () => {
  render(<I18nProvider><SourceCard source={source} readOnly /></I18nProvider>)
  const refresh = screen.getByRole('button', { name: 'Refresh' }) as HTMLButtonElement
  expect(refresh.disabled).toBe(true)
  fireEvent.click(refresh)
  expect(api.sources.refresh).not.toHaveBeenCalled()
})

beforeEach(() => {
  vi.resetAllMocks()
  sockets.handlers.clear()
  localStorage.setItem('ep_locale', 'en')
})
afterEach(() => {
  cleanup()
  localStorage.clear()
})

it('distinguishes new yield, duplicates, cooling skips and shared quality contribution', () => {
  render(<I18nProvider><SourceCard source={{ ...source, lastYield: { at: new Date().toISOString(), parsed: 100, new: 5, existing: 80, duplicate: 10, skipped: 5 }, associatedCount: 85, healthyCount: 7, scoredCount: 4, highQualityCount: 2, qualityUpdatedAt: new Date().toISOString(), consecutiveErrors: 3 }} /></I18nProvider>)
  expect(screen.getByText('Parsed 100 · New 5 · Existing 80 · Within-batch duplicates 10 · Skipped 5')).toBeTruthy()
  expect(screen.getByText('Associated 85 · Healthy 7 · Scored 4 · High quality 2')).toBeTruthy()
  expect(screen.getByText('3 consecutive failures')).toBeTruthy()
})

it('renders a disabled source with unassessed quality and a disabled refresh action', () => {
  render(<I18nProvider><SourceCard source={{ ...source, status: 'disabled', enabled: false }} /></I18nProvider>)
  expect(screen.getByText('Disabled')).toBeTruthy()
  expect(screen.getByText('Not evaluated')).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Actions: Same source' })).toBeTruthy()
  expect((screen.getByRole('button', { name: 'Refresh' }) as HTMLButtonElement).disabled).toBe(true)
})

it('uses the source ID and event type to complete an empty refresh without affecting a same-name source', () => {
  const changed = vi.fn()
  render(<I18nProvider><SourceCard source={source} onChanged={changed} /><SourceCard source={{ ...source, id: 'two' }} /></I18nProvider>)
  act(() => {
    for (const handler of sockets.handlers) handler({ source: source.name, sourceId: 'one', job_id: 'job' }, 'fetch.start')
  })
  expect(screen.getAllByRole('status')).toHaveLength(1)
  expect(screen.queryByText(/\d+%/)).toBeNull()
  act(() => {
    for (const handler of sockets.handlers) handler({ source: source.name, sourceId: 'one', job_id: 'job' }, 'fetch.done')
  })
  expect(screen.queryByRole('status')).toBeNull()
  expect(changed).toHaveBeenCalledOnce()
})

it('keeps a manual refresh busy until its request finishes, then allows another refresh', async () => {
  let finish!: (result: { job_id: string }) => void
  vi.mocked(api.sources.refresh).mockReturnValue(new Promise((resolve) => { finish = resolve }))
  const changed = vi.fn()
  render(<I18nProvider><SourceCard source={source} onChanged={changed} /></I18nProvider>)
  const button = screen.getByRole('button', { name: 'Refresh' }) as HTMLButtonElement
  fireEvent.click(button)
  expect(button.disabled).toBe(true)
  await act(async () => { finish({ job_id: 'job' }) })
  await waitFor(() => expect(button.disabled).toBe(false))
  expect(changed).toHaveBeenCalledOnce()
})

it('ends the busy state on a fetch error', () => {
  render(<I18nProvider><SourceCard source={source} /></I18nProvider>)
  act(() => {
    for (const handler of sockets.handlers) handler({ source: source.name, sourceId: source.id }, 'fetch.start')
  })
  expect(screen.getByRole('status')).toBeTruthy()
  act(() => {
    for (const handler of sockets.handlers) handler({ source: source.name, sourceId: source.id, err: 'upstream timeout' }, 'fetch.error')
  })
  expect(screen.queryByRole('status')).toBeNull()
})
