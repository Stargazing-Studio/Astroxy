import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import type { ReactNode } from 'react'
import { NodesTable } from './nodes-table'
import NodesPage from '@/app/(protected)/nodes/page'
import { I18nProvider } from '@/lib/i18n'
import { api } from '@/lib/api'
import type { ProxyNode } from '@/lib/types'

const navigation = vi.hoisted(() => ({ params: new URLSearchParams() }))
vi.mock('next/navigation', () => ({ useSearchParams: () => navigation.params }))
vi.mock('@/lib/auth-context', () => ({ useAuth: () => ({ role: 'admin' }) }))
vi.mock('@/components/app-shell', () => ({ AppShell: ({ children }: { children: ReactNode }) => <main>{children}</main> }))
vi.mock('@/components/nodes/node-drawer', () => ({ NodeDrawer: () => null }))
vi.mock('@/lib/api', () => ({ ApiError: class extends Error {}, api: { selections: { list: vi.fn().mockResolvedValue({ items: [], references: {} }), save: vi.fn() }, nodes: { list: vi.fn(), regions: vi.fn(), probe: vi.fn(), enable: vi.fn(), remove: vi.fn(), bulk: vi.fn() }, stats: { get: vi.fn() } } }))
vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))

const node = { id: 'first', name: 'First node', protocol: 'HTTP', host: 'example.test', port: 8080, status: 'disabled', latency: 12, successCount: 1, failureCount: 0, createdAt: '2026-11-09T00:00:00Z', uri: 'http://example.test:8080' } as ProxyNode
beforeEach(() => {
  vi.resetAllMocks()
  vi.mocked(api.selections.list).mockResolvedValue({ items: [], references: {} })
  navigation.params = new URLSearchParams()
  window.history.replaceState(null, '', '/nodes')
  localStorage.setItem('ep_locale', 'en')
  vi.mocked(api.nodes.list).mockResolvedValue({ items: [node], total: 1 })
  vi.mocked(api.nodes.regions).mockResolvedValue([])
  vi.mocked(api.stats.get).mockResolvedValue({} as never)
})
afterEach(() => { cleanup(); localStorage.clear() })
const table = () => render(<I18nProvider><NodesTable nodes={[node]} selectedNodes={[]} onSelectNode={() => {}} onSelectAll={() => {}} onNodeClick={() => {}} /></I18nProvider>)
const openMenu = () => fireEvent.keyDown(screen.getByRole('button', { name: 'Actions: First node' }), { key: 'Enter' })

it('restores capability filters from links and clears them with the other filters', async () => {
  navigation.params = new URLSearchParams('capability=forward&status=healthy')
  render(<I18nProvider><NodesPage /></I18nProvider>)
  await waitFor(() => expect(api.nodes.list).toHaveBeenCalledWith(expect.objectContaining({ capability: 'forward', status: 'healthy' }), expect.anything()))
  fireEvent.click(await screen.findByRole('button', { name: 'Clear' }))
  await waitFor(() => expect(api.nodes.list).toHaveBeenLastCalledWith(expect.objectContaining({ capability: undefined, status: undefined }), expect.anything()))
})

it('lets disabled nodes be enabled from the row menu', async () => {
  vi.mocked(api.nodes.enable).mockResolvedValue({ ...node, status: 'healthy' })
  table()
  openMenu()
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Enable' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Confirm' }))
  await waitFor(() => expect(api.nodes.enable).toHaveBeenCalledWith(node.id))
})

it('keeps a row deletion confirmation after a write failure', async () => {
  vi.mocked(api.nodes.remove).mockRejectedValue(new Error('write failed'))
  table()
  openMenu()
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Delete' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Confirm' }))
  await waitFor(() => expect(api.nodes.remove).toHaveBeenCalled())
  await act(async () => {})
  expect(screen.queryByRole('alertdialog')).toBeTruthy()
})

it('keeps a bulk confirmation visible while running and after a request fails', async () => {
  let fail!: (error: Error) => void
  vi.mocked(api.nodes.bulk).mockReturnValue(new Promise((_, reject) => { fail = reject }))
  render(<I18nProvider><NodesPage /></I18nProvider>)
  fireEvent.click(await screen.findByRole('checkbox', { name: 'Select all' }))
  fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Confirm' }))
  await waitFor(() => expect(api.nodes.bulk).toHaveBeenCalledWith([node.id], 'remove'))
  expect(screen.queryByRole('alertdialog')).toBeTruthy()
  await act(async () => { fail(new Error('write failed')) })
  expect(screen.queryByRole('alertdialog')).toBeTruthy()
})


it('exposes sortable headers, a node details button, and a mixed selection state', () => {
  const sort = vi.fn(), open = vi.fn()
  render(<I18nProvider><NodesTable nodes={[node, { ...node, id: 'second', name: 'Second node' }]} selectedNodes={['first']}
    onSelectNode={() => {}} onSelectAll={() => {}} onNodeClick={open} onSort={sort} sortColumn="name" sortDirection="asc" /></I18nProvider>)
  const name = screen.getByRole('button', { name: 'Name' })
  name.focus()
  expect(document.activeElement).toBe(name)
  expect(name.closest('th')?.getAttribute('aria-sort')).toBe('ascending')
  fireEvent.click(name)
  expect(sort).toHaveBeenCalledWith('name')
  fireEvent.click(screen.getByRole('button', { name: 'First node' }))
  expect(open).toHaveBeenCalledWith(node)
  expect(screen.getByRole('checkbox', { name: 'Select all' }).getAttribute('aria-checked')).toBe('mixed')
})


it('restores page, ordering and source filters from the URL and writes changes back', async () => {
  navigation.params = new URLSearchParams('page=3&size=50&sort=latency&dir=desc&country=JP&sourceId=source-a')
  window.history.replaceState(null, '', `/nodes?${navigation.params}`)
  vi.mocked(api.nodes.list).mockResolvedValue({ items: [node], total: 300 })
  render(<I18nProvider><NodesPage /></I18nProvider>)
  await waitFor(() => expect(api.nodes.list).toHaveBeenCalledWith(expect.objectContaining({ page: 3, size: 50, sort: 'latency', dir: 'desc', sourceId: 'source-a', country: 'JP' }), expect.anything()))
  fireEvent.click(await screen.findByRole('button', { name: 'Name' }))
  await waitFor(() => expect(new URLSearchParams(window.location.search).get('sort')).toBe('name'))
  expect(new URLSearchParams(window.location.search).get('sourceId')).toBe('source-a')
  fireEvent.click(screen.getByRole('button', { name: /remove.*source/i }))
  await waitFor(() => expect(new URLSearchParams(window.location.search).has('sourceId')).toBe(false))
})
