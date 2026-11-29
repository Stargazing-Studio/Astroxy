import { selectChoice } from '@/lib/test-controls'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import DistributePage from '@/app/(protected)/distribute/page'
import { I18nProvider } from '@/lib/i18n'
import { api } from '@/lib/api'
import type { ProxyNode } from '@/lib/types'
import { toast } from 'sonner'

vi.mock('@/lib/auth-context', () => ({ useAuth: () => ({ role: 'admin' }) }))
vi.mock('@/components/app-shell', () => ({ AppShell: ({ children }: { children: ReactNode }) => <div>{children}</div> }))
vi.mock('@/lib/api', () => ({ ApiError: class extends Error {}, api: { selections: { list: vi.fn() }, probes: { list: vi.fn() }, distribute: { get: vi.fn(), stats: vi.fn(), download: vi.fn(), refresh: vi.fn() }, sources: { list: vi.fn() } } }))
vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))

const node = (id: string) => ({ id, name: id, status: 'healthy', protocol: 'HTTP', latency: 10 } as ProxyNode)

beforeEach(() => {
  vi.resetAllMocks()
  vi.mocked(api.selections.list).mockResolvedValue({ items: [], references: {} })
  localStorage.setItem('ep_locale', 'en')
  vi.mocked(api.distribute.stats).mockResolvedValue({ totalAvailable: 0, byCountry: {}, byTier: {}, byProtocol: {} })
  vi.mocked(api.sources.list).mockResolvedValue([])
  vi.mocked(api.probes.list).mockResolvedValue([])
  vi.mocked(api.distribute.get).mockResolvedValue({ nodes: [node('first'), node('second')], total: 2 })
})
afterEach(() => { cleanup(); localStorage.clear() })

function showPage() { return render(<I18nProvider><DistributePage /></I18nProvider>) }

it('applies the scenario condition to node requests', async () => {
  vi.mocked(api.distribute.stats).mockResolvedValue({ totalAvailable: 0, byCountry: {}, byTier: {}, byProtocol: {}, scenarios: ['business'] })
  showPage()

  await selectChoice(screen.getByLabelText('Scenario requirement'), 'business' )
  fireEvent.click(screen.getByRole('button', { name: 'Fetch Nodes' }))
  await waitFor(() => expect(api.distribute.get).toHaveBeenCalledWith(expect.objectContaining({ scenario: 'business' }), expect.any(AbortSignal)))
})

it('keeps regional results separate from local refresh and sends exit options', async () => {
  vi.mocked(api.probes.list).mockResolvedValue([{ id: 'tokyo', name: 'Tokyo ISP', enabled: true }] as never)
  vi.mocked(api.distribute.get).mockResolvedValue({ nodes: [node('first')], total: 1, healthView: 'tokyo', returned: 1, uniqueExitIPs: 1, unknownExitIPs: 0 })
  showPage()

  await selectChoice(screen.getByLabelText('Availability from'), 'tokyo' )
  fireEvent.click(screen.getByLabelText('One node per exit IP'))
  fireEvent.click(screen.getByRole('button', { name: 'Fetch Nodes' }))
  await waitFor(() => expect(api.distribute.get).toHaveBeenCalledWith(expect.objectContaining({ probe_view: 'tokyo', unique_exit_ip: true }), expect.anything()))
  fireEvent.click(await screen.findByRole('checkbox', { name: 'first' }))
  const recheck = screen.getByRole('button', { name: 'Recheck on the Regional probes page' }) as HTMLButtonElement
  expect(recheck.disabled).toBe(true)
  fireEvent.click(recheck)
  expect(api.distribute.refresh).not.toHaveBeenCalled()
  expect(screen.getByText('Returned 1 nodes · 1 known independent exits · 0 unknown exits')).toBeTruthy()
})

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
  await waitFor(() => expect(api.distribute.get).toHaveBeenCalledWith(expect.objectContaining({ count: 500 }), expect.any(AbortSignal)))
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

it('copies exactly the checked usable links and offers manual copying without requesting a new set', async () => {
  const uri = 'http://user:p%40ss@[2001:db8::1]:8080'
  vi.mocked(api.distribute.get).mockResolvedValue({nodes:[{...node('first'),uri},{...node('second'),uri:'http://other:80'}, {...node('failed'),status:'unavailable',uri:'http://failed:80'},node('unsupported')],total:4})
  const copy=vi.fn().mockRejectedValue(new Error('clipboard denied'))
  Object.defineProperty(navigator,'clipboard',{configurable:true,value:{writeText:copy}})
  showPage()
  fireEvent.click(screen.getByRole('button',{name:'Fetch Nodes'}))
  fireEvent.click(await screen.findByRole('checkbox',{name:'first'}))
  expect(screen.getByRole('checkbox',{name:'All'}).getAttribute('data-state')).toBe('indeterminate')
  fireEvent.click(screen.getByRole('checkbox',{name:'failed'}))
  fireEvent.click(screen.getByRole('checkbox',{name:'unsupported'}))
  fireEvent.click(screen.getByRole('button',{name:'Use checked proxies'}))
  const input=screen.getByLabelText('Share links for checked proxies') as HTMLTextAreaElement
  expect(input.value).toBe(uri)
  expect(screen.getByText('1 links · 1 not healthy · 1 without a share link')).toBeTruthy()
  fireEvent.click(screen.getByRole('button',{name:'Copy'}))
  expect(await screen.findByRole('status')).toBeTruthy()
  expect(document.activeElement).toBe(input)
  expect(input.selectionEnd).toBe(uri.length)
  expect(copy).toHaveBeenCalledWith(uri)
  expect(api.distribute.get).toHaveBeenCalledOnce()
  expect(api.distribute.download).not.toHaveBeenCalled()
})

it('downloads checked links without resampling and releases the blob after the click', async () => {
  vi.mocked(api.distribute.get).mockResolvedValue({nodes:[{...node('first'),uri:'socks5://user:pass@proxy.example:1080'}, {...node('second'),uri:'http://other:80'}],total:2})
  const create = vi.fn((_blob: Blob)=>'blob:checked')
  Object.defineProperty(URL,'createObjectURL',{configurable:true,value:create})
  Object.defineProperty(URL,'revokeObjectURL',{configurable:true,value:vi.fn()})
  const click=vi.spyOn(HTMLAnchorElement.prototype,'click').mockImplementation(()=>{})
  try {
    showPage()
    fireEvent.click(screen.getByRole('button',{name:'Fetch Nodes'}))
    fireEvent.click(await screen.findByRole('checkbox',{name:'first'}))
    fireEvent.click(screen.getByRole('button',{name:'Use checked proxies'}))
    fireEvent.click(screen.getByRole('button',{name:'Download checked links'}))
    const blob=create.mock.calls[0][0] as Blob
    const text=await new Promise<string>(resolve=>{const reader=new FileReader();reader.onload=()=>resolve(String(reader.result));reader.readAsText(blob)})
    expect(text).toBe('socks5://user:pass@proxy.example:1080')
    expect(click).toHaveBeenCalledOnce()
    expect(api.distribute.download).not.toHaveBeenCalled()
  } finally {click.mockRestore()}
})

it('aborts a pending download on leaving and does not create a late file', async () => {
  let finish!: (text:string)=>void
  vi.mocked(api.distribute.download).mockReturnValue(new Promise(resolve=>{finish=resolve}))
  const click=vi.spyOn(HTMLAnchorElement.prototype,'click').mockImplementation(()=>{})
  try {
    const page=showPage()
    fireEvent.click(screen.getByRole('button',{name:'Download matching nodes'}))
    const signal=vi.mocked(api.distribute.download).mock.calls[0][1]
    expect(signal?.aborted).toBe(false)
    page.unmount()
    expect(signal?.aborted).toBe(true)
    finish('late configuration')
    await Promise.resolve()
    expect(click).not.toHaveBeenCalled()
  } finally {click.mockRestore()}
})

it('excludes a failed recheck from checked links and holds selection while the check runs', async () => {
  vi.mocked(api.distribute.get).mockResolvedValue({nodes:[{...node('first'),uri:'http://first:80'}, {...node('second'),uri:'http://second:80'}],total:2})
  let finish!: (value: unknown)=>void
  vi.mocked(api.distribute.refresh).mockReturnValue(new Promise(resolve=>{finish=resolve}) as never)
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: vi.fn().mockRejectedValue(new Error('clipboard denied')) } })
  showPage()
  fireEvent.click(screen.getByRole('button',{name:'Fetch Nodes'}))
  fireEvent.click(await screen.findByRole('checkbox',{name:'All'}))
  fireEvent.click(screen.getByRole('button',{name:'Use checked proxies'}))
  fireEvent.click(screen.getByRole('button', { name: 'Copy' }))
  expect(await screen.findByRole('status')).toBeTruthy()
  fireEvent.click(screen.getByRole('button',{name:'Refresh Selected'}))
  expect((screen.getByRole('checkbox',{name:'first'}) as HTMLButtonElement).disabled).toBe(true)
  expect((screen.getByRole('button',{name:'Download checked links'}) as HTMLButtonElement).disabled).toBe(true)
  await act(async()=>{finish({nodes:[{...node('first'),status:'unavailable',uri:'http://first:80'},{...node('second'),uri:'http://second:80'}],refreshed:2})})
  expect((screen.getByLabelText('Share links for checked proxies') as HTMLTextAreaElement).value).toBe('http://second:80')
  expect(screen.getByText('1 links · 1 not healthy · 0 without a share link')).toBeTruthy()
  expect(screen.queryByRole('status')).toBeNull()
  expect(screen.getByText('2 shown · 1 healthy · 2 checked')).toBeTruthy()
  expect(toast.success).toHaveBeenCalledWith('Recheck complete', { description: '2 checked · 1 healthy' })
})

it.each(['success', 'failure'])('ignores a late clipboard %s after the selected links change', async (outcome) => {
  vi.mocked(api.distribute.get).mockResolvedValue({ nodes: [{ ...node('first'), uri: 'http://first:80' }, { ...node('second'), uri: 'http://second:80' }], total: 2 })
  let finish!: () => void
  const writeText = vi.fn().mockReturnValue(new Promise<void>((resolve, reject) => {
    finish = () => outcome === 'success' ? resolve() : reject(new Error('clipboard denied'))
  }))
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } })
  showPage()
  fireEvent.click(screen.getByRole('button', { name: 'Fetch Nodes' }))
  fireEvent.click(await screen.findByRole('checkbox', { name: 'first' }))
  fireEvent.click(screen.getByRole('button', { name: 'Use checked proxies' }))
  fireEvent.click(screen.getByRole('button', { name: 'Copy' }))
  fireEvent.click(screen.getByRole('checkbox', { name: 'second' }))
  await act(async () => { finish() })
  expect(writeText).toHaveBeenCalledWith('http://first:80')
  expect(screen.queryByRole('status')).toBeNull()
  expect(toast.success).not.toHaveBeenCalled()
})

it('aborts a pending fetch on leaving', async () => {
  vi.mocked(api.distribute.get).mockReturnValue(new Promise(()=>{}))
  const page=showPage()
  fireEvent.click(screen.getByRole('button',{name:'Fetch Nodes'}))
  const signal=vi.mocked(api.distribute.get).mock.calls[0][1]
  expect(signal?.aborted).toBe(false)
  page.unmount()
  expect(signal?.aborted).toBe(true)
})
