import { selectChoice } from '@/lib/test-controls'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { I18nProvider } from '@/lib/i18n'
import ProbesPage from './page'
import { NavigationGuard } from '@/lib/navigation-guard'

const mock = vi.hoisted(() => ({
  role: 'admin',
  list: vi.fn(),
  matrix: vi.fn(),
  results: vi.fn(),
  create: vi.fn(),
  start: vi.fn(),
  remove: vi.fn(),
  rotate: vi.fn(),
  update: vi.fn(),
  cancel: vi.fn(),
  exportUsable: vi.fn(),
  exportMatrix: vi.fn(),
}))
vi.mock('@/lib/auth-context', () => ({ useAuth: () => ({ role: mock.role }) }))
vi.mock('@/components/app-shell', () => ({
  AppShell: ({ children }: { children: React.ReactNode }) => <main>{children}</main>,
}))
vi.mock('@/lib/api', () => ({ api: { probes: mock } }))
const agent = {
  id: 'cn',
  name: 'Shanghai',
  region: 'China Telecom',
  source_ip: '203.0.113.1',
  status: 'online',
  enabled: true,
  interval_s: 300,
  controller: 'https://controller.example',
  targets: null, echo_urls: null, source_ip_urls: null, timeout_s: 0, concurrency: 0,
}
beforeEach(() => {
  vi.clearAllMocks()
  mock.role = 'admin'
  localStorage.setItem('ep_locale', 'en')
  mock.list.mockResolvedValue([agent, { ...agent, id: 'jp', name: 'Tokyo' }])
  mock.matrix.mockResolvedValue({
    agents: [agent, { ...agent, id: 'jp', name: 'Tokyo' }],
    total: 1,
    items: [
      {
        node_id: 'node',
        name: 'Shared proxy',
        protocol: 'http',
        results: {
          cn: { node_id: 'node', agent_id: 'cn', state: 'unavailable', latency_ms: 0 },
          jp: { node_id: 'node', agent_id: 'jp', state: 'healthy', latency_ms: 42 },
        },
      },
    ],
  })
  mock.results.mockResolvedValue({ items: [], total: 0 })
})
afterEach(cleanup)

function showPage() {
  return render(<I18nProvider><NavigationGuard><ProbesPage /></NavigationGuard></I18nProvider>)
}

it('saves web configuration and downloads the server-generated deployment', async () => {
  const config = { controller: 'https://controller.example', id: 'new', token: 'issued-token', source_ip_urls: ['https://source.example/ip'] }
  mock.create.mockResolvedValue({ agent: { ...agent, id: 'new', name: 'New station' }, token: config.token, config })
  const objectURL = vi.fn((_blob: Blob) => 'blob:test')
  Object.defineProperty(URL, 'createObjectURL', { configurable: true, value: objectURL })
  Object.defineProperty(URL, 'revokeObjectURL', { configurable: true, value: vi.fn() })
  const clicked = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
  showPage()
  fireEvent.click(screen.getByRole('button', { name: 'Add probe' }))
  fireEvent.change(screen.getByLabelText('Probe name'), { target: { value: 'New station' } })
  fireEvent.change(screen.getByLabelText('Controller URL'), { target: { value: config.controller } })
  fireEvent.change(screen.getByLabelText('Source IP lookup URLs'), { target: { value: 'https://source.example/ip\n' } })
  fireEvent.click(screen.getByText('Check parameters'))
  fireEvent.change(screen.getByLabelText('Check targets'), { target: { value: 'https://target.example/204\nhttps://backup.example/204' } })
  fireEvent.change(screen.getByLabelText('Base timeout (seconds)'), { target: { value: '10' } })
  fireEvent.change(screen.getByLabelText('Concurrency'), { target: { value: '2' } })
  fireEvent.click(screen.getByLabelText('Inherit proxy exit IP lookups from controller'))
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(mock.create).toHaveBeenCalledWith(expect.objectContaining({
    controller: config.controller, source_ip_urls: config.source_ip_urls,
    targets: ['https://target.example/204', 'https://backup.example/204'], echo_urls: [], timeout_s: 10, concurrency: 2,
  })))
  fireEvent.click(await screen.findByRole('button', { name: 'Download probe.yaml' }))
  expect(within(screen.getByRole('dialog')).getByText('Probe name: New station')).toBeTruthy()
  const blob = objectURL.mock.calls[0]?.[0] as Blob | undefined
  expect(blob).toBeTruthy()
  const text = await new Promise<string>((resolve) => {
    const reader = new FileReader(); reader.onload = () => resolve(String(reader.result)); reader.readAsText(blob!)
  })
  expect(JSON.parse(text)).toEqual(config)
  expect(screen.getByRole('status').textContent).toContain('Download started')
  fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Close' }))
  expect(await screen.findByRole('alertdialog')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Keep open' }))
  expect(screen.getByRole('dialog')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'I have saved the configuration' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  clicked.mockRestore()
})

it('preserves saved custom settings and unsaved edits after a failed update', async () => {
  mock.list.mockResolvedValue([{ ...agent, source_ip_urls: ['https://source.example/ip'], targets: ['https://target.example/204'], echo_urls: [], timeout_s: 10, concurrency: 2 }])
  mock.update.mockRejectedValue(new Error('Could not save settings'))
  showPage()
  fireEvent.click(await screen.findByRole('button', { name: 'Configure Shanghai' }))
  expect((screen.getByLabelText('Source IP lookup URLs') as HTMLTextAreaElement).value).toBe('https://source.example/ip')
  fireEvent.click(screen.getByText('Check parameters'))
  expect(screen.getByLabelText('Inherit proxy exit IP lookups from controller').getAttribute('aria-checked')).toBe('false')
  fireEvent.change(screen.getByLabelText('Base timeout (seconds)'), { target: { value: '12' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(mock.update).toHaveBeenCalledWith(expect.objectContaining({ timeout_s: 12, concurrency: 2, echo_urls: [] })))
  expect(await screen.findAllByText('Could not save settings')).toHaveLength(1)
  expect((screen.getByLabelText('Base timeout (seconds)') as HTMLInputElement).value).toBe('12')
})
it('compares independent observations and filters one probe', async () => {
  render(
    <I18nProvider>
      <ProbesPage />
    </I18nProvider>
  )
  expect(await screen.findByText('Shared proxy')).toBeTruthy()
  expect(screen.getByText('Available · 42 ms')).toBeTruthy()
  expect(mock.matrix.mock.calls.at(-1)?.[0].summary).toBe(true)
  expect(screen.getByText('Unavailable', { selector: 'span:not([data-slot])' })).toBeTruthy()
  fireEvent.click(screen.getAllByRole('button', { name: 'View results' })[0])
  await waitFor(() => expect(mock.results).toHaveBeenCalled())
  expect(mock.results.mock.calls.at(-1)?.[1].summary).toBe(true)
  fireEvent.change(screen.getByLabelText('Probe source IP'), { target: { value: '203.0.113.9' } })
  await waitFor(() => expect(mock.results.mock.calls.at(-1)?.[1].source_ip).toBe('203.0.113.9'))
})

it('loads full observations only when details open and lets a failed read retry', async () => {
  mock.results.mockRejectedValueOnce(new Error('connection lost')).mockResolvedValueOnce({ total: 1, items: [{
    node_id: 'node', agent_id: 'jp', state: 'healthy', latency_ms: 42,
    observation: { checkedAt: '2026-11-17T00:00:00Z', durationMs: 10, steps: [{ stage: 'target', state: 'passed', target: 'https://details.example', durationMs: 10 }] },
  }] })
  showPage()
  await screen.findByText('Shared proxy')
  expect(mock.results).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'Available · 42 ms' }))
  expect(await screen.findByRole('alert')).toBeTruthy()
  expect(mock.results).toHaveBeenCalledWith('jp', { node_id: 'node', size: 1 }, expect.anything())
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('https://details.example')).toBeTruthy()
})

it('aborts a closed detail read and ignores its late result when another proxy opens', async () => {
  let finish!: (value: unknown) => void
  mock.results.mockReturnValueOnce(new Promise(resolve => { finish = resolve })).mockResolvedValueOnce({ items: [], total: 0 })
  showPage()
  await screen.findByText('Shared proxy')
  fireEvent.click(screen.getByRole('button', { name: 'Available · 42 ms' }))
  const signal = mock.results.mock.calls[0][2] as AbortSignal
  fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Close' }))
  expect(signal.aborted).toBe(true)
  fireEvent.click(screen.getByRole('button', { name: 'Unavailable' }))
  await screen.findByText('This proxy is no longer in the pool. Close the details and refresh the list.')
  await act(async () => { finish({ items: [{ node_id:'node', agent_id:'jp', error:'old detail result' }], total:1 }) })
  expect(screen.queryByText(/old detail result/)).toBeNull()
})
it('preserves form values when creation fails', async () => {
  mock.create.mockRejectedValue(new Error('Name is required'))
  render(
    <I18nProvider>
      <ProbesPage />
    </I18nProvider>
  )
  fireEvent.click(screen.getByRole('button', { name: 'Add probe' }))
  fireEvent.change(screen.getByLabelText('Probe name'), { target: { value: 'New station' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(mock.create).toHaveBeenCalled())
  expect((screen.getByLabelText('Probe name') as HTMLInputElement).value).toBe('New station')
  expect(await screen.findAllByText('Name is required')).toHaveLength(1)
})
it('allows viewers to compare results without management actions', async () => {
  mock.role = 'viewer'
  render(
    <I18nProvider>
      <ProbesPage />
    </I18nProvider>
  )
  await screen.findByText('Shared proxy')
  expect(screen.queryByRole('button', { name: 'Add probe' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Check all' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Configure Shanghai' })).toBeNull()
})
it('reports partial failure when starting several probes', async () => {
  mock.start.mockImplementation((id: string) =>
    id === 'cn' ? Promise.resolve({}) : Promise.reject(new Error('offline storage'))
  )
  render(
    <I18nProvider>
      <ProbesPage />
    </I18nProvider>
  )
  await screen.findByText('Shared proxy')
  fireEvent.click(screen.getByRole('button', { name: 'Check all' }))
  expect((await screen.findByRole('alert')).textContent).toContain('Tokyo: offline storage')
  expect(mock.start).toHaveBeenCalledTimes(2)
})


it('sends regional comparison filters to the server and exports the same full scope', async () => {
  mock.exportMatrix.mockResolvedValue('http://proxy.example:8080')
  Object.defineProperty(URL, 'createObjectURL', { configurable: true, value: vi.fn(() => 'blob:download') })
  Object.defineProperty(URL, 'revokeObjectURL', { configurable: true, value: vi.fn() })
  const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
  try {
    showPage()
    await screen.findByText('Shared proxy')
    await selectChoice(screen.getByLabelText('Probe A'), 'jp' )
    await selectChoice(screen.getByLabelText('Probe B'), 'cn' )
    await waitFor(() => expect(mock.matrix).toHaveBeenCalledWith(expect.objectContaining({ agent_a: 'jp', state_a: 'healthy', agent_b: 'cn', state_b: 'unavailable', comparable: true }), expect.anything()))
    fireEvent.click(screen.getByRole('button', { name: 'Export matches available at A' }))
    await waitFor(() => expect(mock.exportMatrix).toHaveBeenCalledWith(expect.objectContaining({ agent_a: 'jp', agent_b: 'cn', comparable: true }), 'jp'))
    expect(URL.createObjectURL).toHaveBeenCalledOnce()
  } finally { click.mockRestore() }
})

it('does not download an empty export', async () => {
  mock.exportUsable.mockResolvedValue('')
  Object.defineProperty(URL, 'createObjectURL', { configurable: true, value: vi.fn() })
  showPage()
  await screen.findByText('Shared proxy')
  fireEvent.click(screen.getAllByRole('button', { name: 'View results' })[0])
  fireEvent.change(screen.getByLabelText('Search proxies'), { target: { value: 'needle' } })
  await waitFor(() => expect(mock.results.mock.calls.at(-1)?.[1].search).toBe('needle'))
  fireEvent.click(screen.getByRole('button', { name: 'Export usable proxies' }))
  await waitFor(() => expect(mock.exportUsable).toHaveBeenCalledWith('cn', '', { search: 'needle', state: '' }))
  expect(await screen.findByText(/No matching proxies can be exported/)).toBeTruthy()
  expect(URL.createObjectURL).not.toHaveBeenCalled()
})

it('clears an empty regional comparison without losing the result view', async () => {
  mock.matrix.mockResolvedValue({ agents: [agent], items: [], total: 0 })
  showPage()
  await screen.findByRole('button', { name: 'Configure Shanghai' })
  await selectChoice(screen.getByLabelText('Probe A'), 'cn' )
  await waitFor(() => expect(mock.matrix.mock.calls.at(-1)?.[0].agent_a).toBe('cn'))
  fireEvent.click(await screen.findByRole('button', { name: 'Clear filters' }))
  await waitFor(() => expect(mock.matrix.mock.calls.at(-1)?.[0].agent_a).toBeUndefined())
  expect(screen.getByLabelText('Probe A')).toBeTruthy()
})

it('shows full filtered coverage separately from historical run results', async () => {
  mock.list.mockResolvedValue([{ ...agent, run: { state: 'running', done: 10, total: 100, healthy: 10, unhealthy: 0, skipped: 0,
    pace: { processed_per_second: 0.1, estimated_total_s: 1000, remaining_s: 900, freshness_window_s: 900, coverage_limited: true } } }])
  mock.results.mockResolvedValue({ items: [], total: 100, coverage: { total: 100, healthy: 3, unavailable: 2, pending: 90, stale: 5, skipped: 0 } })
  showPage()
  fireEvent.click(await screen.findByRole('button', { name: 'View results' }))
  expect(await screen.findByText('Fresh results: 5/100 matching proxies')).toBeTruthy()
  expect(screen.getByText(/This run: passed 10/)).toBeTruthy()
  expect(screen.getByText(/full run exceeds the 15-minute/)).toBeTruthy()
})

it('waits for Chinese composition before searching', async () => {
  showPage()
  await screen.findByText('Shared proxy')
  const input = screen.getByRole('textbox', { name: 'Search proxies' })
  fireEvent.compositionStart(input)
  fireEvent.change(input, { target: { value: 'shanghai' } })
  await act(async () => { await new Promise(resolve => setTimeout(resolve, 350)) })
  expect(mock.matrix.mock.calls.at(-1)?.[0].search).toBe('')
  fireEvent.change(input, { target: { value: '上海' } })
  fireEvent.compositionEnd(input)
  await waitFor(() => expect(mock.matrix.mock.calls.at(-1)?.[0].search).toBe('上海'))
})

it('protects edits when closing and preserves the draft when cancelling deletion', async () => {
  showPage()
  fireEvent.click(await screen.findByRole('button', { name: 'Configure Shanghai' }))
  fireEvent.change(screen.getByLabelText('Probe name'), { target: { value: 'Changed name' } })
  fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Close' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Stay' }))
  expect((screen.getByLabelText('Probe name') as HTMLInputElement).value).toBe('Changed name')
  fireEvent.click(screen.getByRole('button', { name: 'Delete probe' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Cancel' }))
  expect((screen.getByLabelText('Probe name') as HTMLInputElement).value).toBe('Changed name')
})

it('keeps a failed deletion available for retry', async () => {
  mock.remove.mockRejectedValue(new Error('storage unavailable'))
  showPage()
  fireEvent.click(await screen.findByRole('button', { name: 'Configure Shanghai' }))
  fireEvent.click(screen.getByRole('button', { name: 'Delete probe' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Confirm' }))
  await waitFor(() => expect(within(screen.getByRole('alertdialog')).getByRole('alert').textContent).toBe('storage unavailable'))
  expect(mock.remove).toHaveBeenCalledWith('cn')
  expect((within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Confirm' }) as HTMLButtonElement).disabled).toBe(false)
})
