import { selectChoice } from '@/lib/test-controls'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import SubscriptionsPage from '@/app/(protected)/subscriptions/page'
import { I18nProvider } from '@/lib/i18n'
import { api } from '@/lib/api'
import { toast } from 'sonner'

const auth = vi.hoisted(() => ({ role: 'admin' }))
vi.mock('@/lib/auth-context', () => ({ useAuth: () => auth }))
vi.mock('@/components/app-shell', () => ({ AppShell: ({ children }: { children: ReactNode }) => <div>{children}</div> }))
vi.mock('@/lib/api', () => ({ api: { grants: { list: vi.fn() }, entryKeys: { list: vi.fn() }, selections: { list: vi.fn().mockResolvedValue({ items: [], references: {} }), save: vi.fn() }, config: { get: vi.fn(), save: vi.fn() }, probes: { list: vi.fn() }, sub: { meta: vi.fn(), download: vi.fn() } } }))
vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))

const meta = { clashUrl: 'https://pool.test/api/sub?format=clash', v2rayUrl: '', plainUrl: '', subToken: 'subscription-secret', groups: [] }

beforeEach(() => {
  vi.resetAllMocks()
  vi.mocked(api.grants.list).mockResolvedValue({ items: [] })
  vi.mocked(api.entryKeys.list).mockResolvedValue({ keys: [] })
  vi.mocked(api.selections.list).mockResolvedValue({ items: [], references: {} })
  localStorage.setItem('ep_locale', 'en')
  auth.role = 'admin'
  vi.mocked(api.sub.meta).mockResolvedValue(meta)
  vi.mocked(api.probes.list).mockResolvedValue([])
  vi.mocked(api.config.get).mockResolvedValue({} as never)
  vi.mocked(api.sub.download).mockResolvedValue('proxies: []\n')
  vi.stubGlobal('URL', class extends URL {
    static createObjectURL = vi.fn(() => 'blob:subscription')
    static revokeObjectURL = vi.fn()
  })
  vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
})

afterEach(() => { cleanup(); vi.restoreAllMocks(); vi.unstubAllGlobals(); localStorage.clear() })

function showPage() { return render(<I18nProvider><SubscriptionsPage /></I18nProvider>) }
async function ready() {
  await waitFor(() => expect((screen.getByLabelText('clash subscription URL') as HTMLInputElement).value).toContain('subscription-secret'))
}

it('keeps a scenario requirement in copied and downloaded subscriptions', async () => {
  vi.mocked(api.sub.meta).mockResolvedValue({ ...meta, scenarios: ['business'] })
  showPage()
  await ready()
  await selectChoice(screen.getByLabelText('Scenario requirement'), 'business' )
  const link = new URL((screen.getByLabelText('clash subscription URL') as HTMLInputElement).value)
  expect(link.searchParams.get('scenario')).toBe('business')
  fireEvent.click(screen.getAllByRole('button', { name: 'Download' })[0])
  await waitFor(() => expect(api.sub.download).toHaveBeenCalledWith(expect.objectContaining({ scenario: 'business' }), expect.any(AbortSignal)))
})

it('downloads the same filters and token shown in the copied link', async () => {
  showPage()
  await ready()
  fireEvent.change(screen.getByLabelText('Limit'), { target: { value: '7' } })
  fireEvent.change(screen.getByLabelText('Token'), { target: { value: 'custom+/token' } })
  const link = new URL((screen.getByLabelText('clash subscription URL') as HTMLInputElement).value)
  expect(link.searchParams.get('token')).toBe('custom+/token')
  expect(link.searchParams.get('limit')).toBe('7')
  fireEvent.click(screen.getAllByRole('button', { name: 'Download' })[0])
  await waitFor(() => expect(api.sub.download).toHaveBeenCalledWith(expect.objectContaining({ format: 'clash', limit: 7, token: 'custom+/token' }), expect.any(AbortSignal)))
  await waitFor(() => expect(HTMLAnchorElement.prototype.click).toHaveBeenCalledOnce())
  expect(URL.revokeObjectURL).toHaveBeenCalledWith('blob:subscription')
})

it('uses the chosen probe and exit policy in links and downloads', async () => {
  vi.mocked(api.probes.list).mockResolvedValue([{ id: 'shanghai', name: 'Shanghai ISP', enabled: true }] as never)
  showPage()
  await ready()

  await selectChoice(screen.getByLabelText('Availability from'), 'shanghai' )
  await waitFor(() => expect(api.sub.meta).toHaveBeenCalledWith(expect.anything(), 'shanghai'))
  fireEvent.click(screen.getByLabelText('One node per exit IP'))
  const link = new URL((screen.getByLabelText('clash subscription URL') as HTMLInputElement).value)
  expect(link.searchParams.get('probe_view')).toBe('shanghai')
  expect(link.searchParams.get('unique_exit_ip')).toBe('true')
  expect(link.searchParams.has('unknown_exit_ip')).toBe(false)
  fireEvent.click(screen.getAllByRole('button', { name: 'Download' })[0])
  await waitFor(() => expect(api.sub.download).toHaveBeenCalledWith(expect.objectContaining({ probe_view: 'shanghai', unique_exit_ip: true }), expect.anything()))
})

it('keeps download errors in the page and allows a corrected token to retry', async () => {
  vi.mocked(api.sub.download).mockRejectedValueOnce(new Error('subscription token required'))
  showPage()
  await ready()
  fireEvent.click(screen.getAllByRole('button', { name: 'Download' })[0])
  await waitFor(() => expect(toast.error).toHaveBeenCalledWith('Subscription download failed', { description: 'subscription token required' }))
  expect(HTMLAnchorElement.prototype.click).not.toHaveBeenCalled()
  fireEvent.change(screen.getByLabelText('Token'), { target: { value: 'corrected-token' } })
  fireEvent.click(screen.getAllByRole('button', { name: 'Download' })[0])
  await waitFor(() => expect(HTMLAnchorElement.prototype.click).toHaveBeenCalledOnce())
  expect(api.sub.download).toHaveBeenLastCalledWith(expect.objectContaining({ token: 'corrected-token' }), expect.any(AbortSignal))
})

it.each(['-1', '0', '1.5', '9007199254740992'])('rejects invalid limit %s instead of dropping the filter', async (limit) => {
  showPage()
  await ready()
  fireEvent.change(screen.getByLabelText('Limit'), { target: { value: limit } })
  expect(screen.getByRole('alert').textContent).toContain('positive whole number')
  for (const button of screen.getAllByRole('button', { name: /^(Copy|Download)$/ })) expect((button as HTMLButtonElement).disabled).toBe(true)
  expect(api.sub.download).not.toHaveBeenCalled()
  fireEvent.change(screen.getByLabelText('Limit'), { target: { value: '' } })
  expect(screen.queryByRole('alert')).toBeNull()
  expect((screen.getAllByRole('button', { name: 'Download' })[0] as HTMLButtonElement).disabled).toBe(false)
})

it('distinguishes a hidden token from an unconfigured subscription', async () => {
  auth.role = 'operator'
  vi.mocked(api.sub.meta).mockResolvedValue({ ...meta, subToken: '' })
  showPage()
  expect(await screen.findByText('Subscription token required')).toBeTruthy()
  expect(screen.queryByText('Subscription token not configured')).toBeNull()
  fireEvent.change(screen.getByLabelText('Token'), { target: { value: 'shared-token' } })
  expect((screen.getAllByRole('button', { name: 'Download' })[0] as HTMLButtonElement).disabled).toBe(false)
})

it('disables every format when metadata fails and reloads through retry', async () => {
  vi.mocked(api.sub.meta).mockRejectedValueOnce(new Error('database unavailable'))
  showPage()
  expect((await screen.findByRole('alert')).textContent).toContain('database unavailable')
  for (const button of screen.getAllByRole('button', { name: /^(Copy|Download)$/ })) expect((button as HTMLButtonElement).disabled).toBe(true)
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
  await ready()
  expect(screen.queryByRole('alert')).toBeNull()
})

it('cancels pending metadata and download reads when leaving the page', async () => {
  vi.mocked(api.sub.download).mockReturnValue(new Promise(() => {}))
  const page = showPage()
  await ready()
  fireEvent.click(screen.getAllByRole('button', { name: 'Download' })[0])
  const signal = vi.mocked(api.sub.download).mock.calls[0][1]
  expect(signal?.aborted).toBe(false)
  page.unmount()
  expect(signal?.aborted).toBe(true)
})

it('selects the exact subscription URL for manual copying when clipboard access fails', async () => {
  Object.defineProperty(navigator,'clipboard',{configurable:true,value:{writeText:vi.fn().mockRejectedValue(new Error('denied'))}})
  showPage()
  await ready()
  const input=screen.getByLabelText('clash subscription URL') as HTMLInputElement
  fireEvent.click(screen.getAllByRole('button',{name:'Copy'})[0])
  expect(await screen.findByText('Clipboard access is unavailable. The text is selected; copy it manually.')).toBeTruthy()
  expect(document.activeElement).toBe(input)
  expect(input.selectionStart).toBe(0)
  expect(input.selectionEnd).toBe(input.value.length)
  expect(navigator.clipboard.writeText).toHaveBeenCalledWith(input.value)
  fireEvent.change(screen.getByLabelText('Token'),{target:{value:'changed-token'}})
  expect(screen.queryByText('Clipboard access is unavailable. The text is selected; copy it manually.')).toBeNull()
})
