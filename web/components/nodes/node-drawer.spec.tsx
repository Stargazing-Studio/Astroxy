import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { NodeDrawer } from './node-drawer'
import { I18nProvider } from '@/lib/i18n'
import { api } from '@/lib/api'
import type { ProxyNode } from '@/lib/types'
import { toast } from 'sonner'

vi.mock('@/lib/auth-context', () => ({ useAuth: () => ({ role: 'operator' }) }))
vi.mock('@/lib/api', () => ({ ApiError: class extends Error {}, api: { probes: { matrix: vi.fn() }, nodes: { list: vi.fn(), get: vi.fn(), probe: vi.fn(), enable: vi.fn(), disable: vi.fn(), blacklist: vi.fn(), remove: vi.fn() }, events: { list: vi.fn() } } }))
vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))

const node = { id: 'first', name: 'First node', protocol: 'HTTP', host: 'example.test', port: 8080, status: 'healthy', latency: 12, successCount: 1, failureCount: 0, createdAt: '2026-11-09T00:00:00Z', uri: 'http://example.test:8080' } as ProxyNode
const callbacks = { onClose: vi.fn(), onChanged: vi.fn() }
beforeEach(() => {
  vi.resetAllMocks()
  localStorage.setItem('ep_locale', 'en')
  vi.mocked(api.nodes.list).mockResolvedValue({ items: [], total: 0 })
  vi.mocked(api.nodes.get).mockResolvedValue(node)
  vi.mocked(api.events.list).mockResolvedValue([])
})
afterEach(() => { cleanup(); localStorage.clear() })
const view = (value = node, open = true) => <I18nProvider><NodeDrawer node={value} open={open} {...callbacks} /></I18nProvider>
const actions = async () => {
  await screen.findByText('12ms')
  fireEvent.mouseDown(screen.getByRole('tab', { name: 'Actions' }), { button: 0 })
}

it('shows stability sample counts and coverage without presenting them as daily uptime', async () => {
  const value = { ...node, stability: { samples: 8, successes: 5, transitions: 4, since: '2026-11-20T00:00:00Z', until: '2026-11-20T01:00:00Z' } }
  vi.mocked(api.nodes.get).mockResolvedValue(value)
  render(view(value))
  expect(await screen.findByText('8 checks · 5 successes · 4 outcome changes')).toBeTruthy()
  expect(screen.getByText(/Sample success rate is not daily uptime/)).toBeTruthy()
})

it('shows fresh health after probing and reads events only when the timeline opens', async () => {
  vi.mocked(api.nodes.probe).mockResolvedValue({ healthy: true, latency: 87 })
  render(view())
  await actions()
  expect(api.events.list).not.toHaveBeenCalled()
  vi.mocked(api.nodes.get).mockResolvedValue({ ...node, latency: 87 })
  fireEvent.click(screen.getByRole('button', { name: /Probe node/ }))
  await waitFor(() => expect(callbacks.onChanged).toHaveBeenCalled())
  fireEvent.mouseDown(screen.getByRole('tab', { name: 'Overview' }), { button: 0 })
  expect(await screen.findByText('87ms')).toBeTruthy()
  fireEvent.mouseDown(screen.getByRole('tab', { name: 'Timeline' }), { button: 0 })
  await waitFor(() => expect(api.events.list).toHaveBeenCalledWith(100, expect.any(AbortSignal)))
})

it('refreshes skipped check details without inventing a zero-percent success rate', async () => {
  vi.mocked(api.nodes.probe).mockRejectedValue(new Error('check skipped: policy_blocked'))
  render(view())
  await actions()
  vi.mocked(api.nodes.get).mockResolvedValue({ ...node, successCount: 0, failureCount: 0, status: 'pending', statusReason: 'policy_blocked', observation: { checkedAt: new Date().toISOString(), durationMs: 0, skipped: 'policy_blocked', steps: [] } })
  fireEvent.click(screen.getByRole('button', { name: /Probe node/ }))
  await waitFor(() => expect(callbacks.onChanged).toHaveBeenCalled())
  fireEvent.mouseDown(screen.getByRole('tab', { name: 'Overview' }), { button: 0 })
  expect(await screen.findAllByText(/Availability was not measured/)).toHaveLength(1)
  expect(screen.queryByText('0%')).toBeNull()
})

it('does not invent an incomplete share link when the backend cannot export a node', async () => {
  const unexportable = { ...node, uri: '' }
  vi.mocked(api.nodes.get).mockResolvedValue(unexportable)
  const copy = vi.fn()
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: copy } })
  render(view(unexportable))
  await screen.findByText('12ms')
  fireEvent.click(screen.getByRole('button', { name: 'Copy URI' }))
  expect((screen.getByRole('button', { name: 'Copy URI' }) as HTMLButtonElement).disabled).toBe(true)
  fireEvent.mouseDown(screen.getByRole('tab', { name: 'Actions' }), { button: 0 })
  expect(await screen.findByText('This node has no exportable share link.')).toBeTruthy()
  expect(copy).not.toHaveBeenCalled()
})

it('offers enable for a disabled node and displays the returned state immediately', async () => {
  const disabled = { ...node, status: 'disabled' as const }
  vi.mocked(api.nodes.get).mockResolvedValue(disabled)
  vi.mocked(api.nodes.enable).mockResolvedValue(node)
  render(view(disabled))
  await actions()
  fireEvent.click(screen.getByRole('button', { name: /^Enable/ }))
  await waitFor(() => expect(api.nodes.enable).toHaveBeenCalledWith(node.id))
  expect(await screen.findByText('Healthy')).toBeTruthy()
})

it('keeps a failed deletion confirm open and closes the drawer only after success', async () => {
  vi.mocked(api.nodes.remove).mockRejectedValueOnce(new Error('write failed')).mockResolvedValueOnce(undefined)
  render(view())
  await actions()
  fireEvent.click(screen.getByRole('button', { name: /^Remove/ }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Confirm' }))
  await waitFor(() => expect(api.nodes.remove).toHaveBeenCalledTimes(1))
  await act(async () => {})
  expect(screen.queryByRole('alertdialog')).toBeTruthy()
  expect(callbacks.onClose).not.toHaveBeenCalled()
  fireEvent.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Confirm' }))
  await waitFor(() => expect(callbacks.onClose).toHaveBeenCalledOnce())
})

it('resets a confirmation when switching nodes and ignores late deletion close', async () => {
  let finish!: () => void
  vi.mocked(api.nodes.remove).mockReturnValue(new Promise(resolve => { finish = resolve }))
  const rendered = render(view())
  await actions()
  fireEvent.click(screen.getByRole('button', { name: /^Remove/ }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Confirm' }))
  const other = { ...node, id: 'other', name: 'Other node' }
  vi.mocked(api.nodes.get).mockResolvedValue(other)
  rendered.rerender(view(other))
  expect(screen.queryByRole('alertdialog')).toBeNull()
  await act(async () => { finish() })
  expect(callbacks.onClose).not.toHaveBeenCalled()
  expect(screen.getByText('Other node')).toBeTruthy()
})

it('shows read failures with retry and makes no requests while closed', async () => {
  const rendered = render(view(node, false))
  await act(async () => {})
  expect(api.nodes.get).not.toHaveBeenCalled()
  expect(api.events.list).not.toHaveBeenCalled()
  vi.mocked(api.nodes.get).mockRejectedValueOnce(new Error('read unavailable'))
  rendered.rerender(view())
  expect(await screen.findByRole('alert')).toHaveProperty('textContent', expect.stringContaining('read unavailable'))
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
  await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
})


it('loads regional results by exact node ID and keeps local status independent', async () => {
  vi.mocked(api.nodes.get).mockResolvedValue(node)
  vi.mocked(api.probes.matrix).mockResolvedValue({ agents: [{ id: 'tokyo', name: 'Tokyo', region: 'JP', source_ip: '203.0.113.1' }], items: [{ node_id: node.id, results: { tokyo: { state: 'healthy', egress_ip: '203.0.113.2' } } }], total: 1 } as never)
  render(view())
  await screen.findByText('12ms')
  fireEvent.mouseDown(screen.getByRole('tab', { name: 'Compare regions' }), { button: 0 })
  expect(await screen.findByText('Tokyo · JP')).toBeTruthy()
  expect(api.probes.matrix).toHaveBeenCalledWith({ node_id: node.id }, expect.anything())
  expect(screen.getByText('Available')).toBeTruthy()
})
