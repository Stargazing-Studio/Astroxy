import type { ReactNode } from 'react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import DistributePage from '@/app/(protected)/distribute/page'
import { I18nProvider } from '@/lib/i18n'
import { api } from '@/lib/api'
import type { ProxyNode } from '@/lib/types'
import { toast } from 'sonner'

vi.mock('@/lib/auth-context', () => ({ useAuth: () => ({ role: 'admin' }) }))
vi.mock('@/components/app-shell', () => ({ AppShell: ({ children }: { children: ReactNode }) => <div>{children}</div> }))
vi.mock('@/lib/api', () => ({ ApiError: class extends Error {}, api: { distribute: { get: vi.fn(), stats: vi.fn(), download: vi.fn(), refresh: vi.fn() }, sources: { list: vi.fn() } } }))
vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))

const node = (id: string) => ({ id, name: id, status: 'healthy', protocol: 'HTTP', latency: 10 } as ProxyNode)

beforeEach(() => {
  vi.resetAllMocks()
  localStorage.setItem('ep_locale', 'en')
  vi.mocked(api.distribute.stats).mockResolvedValue({ totalAvailable: 0, byCountry: {}, byTier: {}, byProtocol: {} })
  vi.mocked(api.sources.list).mockResolvedValue([])
  vi.mocked(api.distribute.get).mockResolvedValue({ nodes: [node('first'), node('second')], total: 2 })
})
afterEach(() => { cleanup(); localStorage.clear() })

function showPage() { return render(<I18nProvider><DistributePage /></I18nProvider>) }

it.each(['', '-1', '0', '1.5', '501'])('blocks invalid count %s instead of requesting the default count', async (count) => {
  showPage()
  await waitFor(() => expect(api.distribute.stats).toHaveBeenCalled())
  const input = screen.getByLabelText('Count')
  fireEvent.change(input, { target: { value: count } })
  expect(input.getAttribute('aria-invalid')).toBe('true')
  const fetch = screen.getByRole('button', { name: 'Fetch Nodes' }) as HTMLButtonElement
  expect(fetch.disabled).toBe(true)
  expect((screen.getByRole('button', { name: 'Download matching nodes' }) as HTMLButtonElement).disabled).toBe(true)
  fireEvent.click(fetch)
  expect(api.distribute.get).not.toHaveBeenCalled()
  fireEvent.change(input, { target: { value: '500' } })
  expect(fetch.disabled).toBe(false)
  fireEvent.click(fetch)
  await waitFor(() => expect(api.distribute.get).toHaveBeenCalledWith(expect.objectContaining({ count: 500 })))
})

it('prunes removed selections while preserving failed nodes for retry', async () => {
  vi.mocked(api.distribute.refresh).mockResolvedValue({ nodes: [], refreshed: 0, errors: [{ id: 'second', error: 'write failed' }] })
  showPage()
  fireEvent.click(screen.getByRole('button', { name: 'Fetch Nodes' }))
  fireEvent.click(await screen.findByRole('checkbox', { name: 'first' }))
  fireEvent.click(screen.getByRole('checkbox', { name: 'second' }))
  fireEvent.click(screen.getByRole('button', { name: 'Refresh Selected' }))
  await waitFor(() => expect(screen.queryByRole('checkbox', { name: 'first' })).toBeNull())
  expect(screen.getByRole('checkbox', { name: 'second' }).getAttribute('data-state')).toBe('checked')
  expect(screen.getByRole('checkbox', { name: 'All' }).getAttribute('data-state')).toBe('checked')
  expect(toast.error).toHaveBeenCalledWith('Failed to refresh nodes', { description: 'second: write failed' })
  fireEvent.click(screen.getByRole('button', { name: 'Refresh Selected' }))
  await waitFor(() => expect(api.distribute.refresh).toHaveBeenLastCalledWith(['second']))
})

it('distinguishes an empty result from an unfetched request and retries failed source reads', async () => {
  vi.mocked(api.sources.list).mockRejectedValueOnce(new Error('source database unavailable'))
  vi.mocked(api.distribute.get).mockResolvedValue({ nodes: [], total: 0 })
  showPage()
  expect((await screen.findByRole('alert')).textContent).toContain('source database unavailable')
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
  await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
  expect(screen.getByText('No nodes selected yet. Set filters and fetch.')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Fetch Nodes' }))
  expect(await screen.findByText('No available nodes match these filters. Adjust the filters and fetch again.')).toBeTruthy()
})
