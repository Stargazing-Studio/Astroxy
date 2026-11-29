import type { ReactNode } from 'react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { I18nProvider } from '@/lib/i18n'
import { api } from '@/lib/api'
import { NavigationGuard } from '@/lib/navigation-guard'
import { ManualNodesPanel } from '@/components/sources/manual-nodes-panel'
import NodesPage from '@/app/(protected)/nodes/page'
import SourcesPage from '@/app/(protected)/sources/page'
import type { ProxyNode } from '@/lib/types'

const navigation = vi.hoisted(() => ({ params: new URLSearchParams('country=JP&tier=fast'), role: 'admin' }))
vi.mock('next/navigation', () => ({ useSearchParams: () => navigation.params, useRouter: () => ({ push: vi.fn() }) }))
vi.mock('@/lib/auth-context', () => ({ useAuth: () => ({ role: navigation.role, isAdmin: navigation.role === 'admin' }) }))
vi.mock('@/components/app-shell', () => ({ AppShell: ({ children }: { children: ReactNode }) => <div>{children}</div> }))
vi.mock('@/components/nodes/node-drawer', () => ({ NodeDrawer: () => null }))
vi.mock('@/components/sources/source-card', () => ({ SourceCard: ({ source, onEdit }: { source: { name: string }; onEdit: (source: unknown) => void }) => <button onClick={() => onEdit(source)}>Edit {source.name}</button> }))
vi.mock('@/components/nodes/nodes-table', () => ({ NodesTable: () => <div>Node rows</div> }))
vi.mock('@/lib/api', () => ({
  ApiError: class extends Error {},
  api: {
    nodes: { list: vi.fn(), regions: vi.fn(), update: vi.fn(), bulk: vi.fn() },
    stats: { get: vi.fn() },
    sources: { list: vi.fn(), update: vi.fn() },
  },
}))
vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))

const node = { id: 'node', name: 'Authenticated node', protocol: 'HTTP', host: 'example.com', port: 80, status: 'pending', enabled: true, uri: 'http://user:secret%20value@example.com:80', successCount: 0, failureCount: 0 } as ProxyNode

beforeEach(() => {
  vi.resetAllMocks()
  localStorage.setItem('ep_locale', 'en')
  navigation.role = 'admin'
  navigation.params = new URLSearchParams('country=JP&tier=fast')
  vi.mocked(api.nodes.list).mockResolvedValue({ items: [node], total: 1 })
  vi.mocked(api.nodes.regions).mockResolvedValue([])
  vi.mocked(api.stats.get).mockResolvedValue({} as never)
  vi.mocked(api.sources.list).mockResolvedValue([])
})
afterEach(() => { cleanup(); localStorage.clear() })

function page(children: ReactNode) { return <I18nProvider>{children}</I18nProvider> }

it('passes group filters to the node API and follows search navigation within the page', async () => {
  const view = render(page(<NodesPage />))
  await waitFor(() => expect(api.nodes.list).toHaveBeenCalledWith(expect.objectContaining({ country: 'JP', tier: 'fast' }), expect.any(AbortSignal)))
  navigation.params = new URLSearchParams('search=other&status=healthy&protocol=VLESS')
  view.rerender(page(<NodesPage />))
  await waitFor(() => expect(api.nodes.list).toHaveBeenLastCalledWith(expect.objectContaining({ search: 'other', status: 'healthy', protocol: 'VLESS', country: undefined, tier: undefined }), expect.any(AbortSignal)))
  fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'typed locally' } })
  await waitFor(() => expect(api.nodes.list).toHaveBeenLastCalledWith(expect.objectContaining({ search: 'typed locally' }), expect.any(AbortSignal)))
})

it('shows removable group filters and distinguishes no matches from an empty pool', async () => {
  vi.mocked(api.nodes.list).mockResolvedValue({ items: [], total: 0 })
  render(page(<NodesPage />))
  expect(await screen.findByText('No matching nodes')).toBeTruthy()
  expect(screen.getByText('Country: JP')).toBeTruthy()
  expect(screen.getByText('Speed Tier: Fast')).toBeTruthy()
  expect(screen.queryByText('No nodes yet')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Remove Country filter' }))
  await waitFor(() => expect(api.nodes.list).toHaveBeenLastCalledWith(expect.objectContaining({ country: undefined, tier: 'fast' }), expect.any(AbortSignal)))
  fireEvent.click(screen.getByRole('button', { name: 'Remove Speed Tier filter' }))
  await waitFor(() => expect(api.nodes.list).toHaveBeenLastCalledWith(expect.objectContaining({ country: undefined, tier: undefined }), expect.any(AbortSignal)))
  expect(await screen.findByText('No nodes yet')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Clear filters' })).toBeNull()
})

it('preserves encoded credentials when editing a manual node name', async () => {
  render(page(<ManualNodesPanel />))
  fireEvent.click(await screen.findByRole('button', { name: 'Edit' }))
  fireEvent.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() => expect(api.nodes.update).toHaveBeenCalledWith('node', expect.objectContaining({ username: 'user', password: 'secret value' })))
})

it('disables manual writes for a viewer while keeping the list readable', async () => {
  render(page(<ManualNodesPanel readOnly />))
  const edit = await screen.findByRole('button', { name: 'Edit' }) as HTMLButtonElement
  expect(edit.disabled).toBe(true)
  expect((screen.getByRole('button', { name: 'Add node' }) as HTMLButtonElement).disabled).toBe(true)
  expect(screen.getByText(node.name)).toBeTruthy()
  expect(api.nodes.update).not.toHaveBeenCalled()
})

it('round-trips source protocol, timeout and a custom refresh interval through the edit form', async () => {
  vi.mocked(api.sources.list).mockResolvedValue([{ id: 'source', name: 'SOCKS list', url: 'https://example.com/list', status: 'active', enabled: true, nodeCount: 0, format: 'raw', scheme: 'socks5', timeout_s: 42, refreshInterval: '45m' }])
  render(page(<SourcesPage />))
  fireEvent.click(await screen.findByRole('button', { name: 'Edit SOCKS list' }))
  expect((screen.getByLabelText('Fetch timeout (seconds)') as HTMLInputElement).value).toBe('42')
  expect(screen.getByRole('combobox', { name: 'Refresh interval' }).textContent).toBe('45m')
  fireEvent.change(screen.getByLabelText('Fetch timeout (seconds)'), { target: { value: '60' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() => expect(api.sources.update).toHaveBeenCalledWith('source', expect.objectContaining({ scheme: 'socks5', timeout_s: 60, refreshInterval: '45m', format: 'raw' })))
})

it('shows a failed source read and retry instead of the empty-source prompt', async () => {
  vi.mocked(api.sources.list).mockRejectedValueOnce(new Error('database unavailable'))
  render(page(<SourcesPage />))
  expect(await screen.findByRole('alert')).toHaveProperty('textContent', expect.stringContaining('database unavailable'))
  expect(screen.queryByText('No sources yet')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
  await waitFor(() => expect(api.sources.list).toHaveBeenCalledTimes(2))
})

it('disables source changes and refresh for a viewer', async () => {
  navigation.role = 'viewer'
  render(page(<SourcesPage />))
  await waitFor(() => expect(api.sources.list).toHaveBeenCalled())
  expect((screen.getByRole('button', { name: 'Refresh all' }) as HTMLButtonElement).disabled).toBe(true)
  for (const add of screen.getAllByRole('button', { name: 'Add source' })) {
    expect((add as HTMLButtonElement).disabled).toBe(true)
  }
})

it('preserves a source draft when cancelling close and blocks closing during save', async () => {
  vi.mocked(api.sources.list).mockResolvedValue([{ id: 'source', name: 'Draft', url: 'https://example.com/list', status: 'active', enabled: true, nodeCount: 0, format: 'raw' }])
  let resolve!: (value: unknown) => void
  vi.mocked(api.sources.update).mockReturnValue(new Promise(done => { resolve = done }) as never)
  render(page(<NavigationGuard><SourcesPage /></NavigationGuard>))
  fireEvent.click(await screen.findByRole('button', { name: 'Edit Draft' }))
  fireEvent.change(screen.getByLabelText(/Name/), { target: { value: 'Edited draft' } })
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  await screen.findByRole('alertdialog')
  fireEvent.click(screen.getByRole('button', { name: 'Stay' }))
  expect((screen.getByLabelText(/Name/) as HTMLInputElement).value).toBe('Edited draft')
  fireEvent.click(screen.getByRole('button', { name: 'Save changes' }))
  fireEvent.click(screen.getByRole('button', { name: 'Close' }))
  expect(screen.getByRole('dialog')).toBeTruthy()
  resolve({})
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
})
