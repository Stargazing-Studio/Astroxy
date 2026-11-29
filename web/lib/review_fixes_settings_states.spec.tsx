import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { I18nProvider, useI18n } from '@/lib/i18n'
import { api, ApiError } from '@/lib/api'
import SettingsPage from '@/app/(protected)/settings/page'
import { toast } from 'sonner'

// ---- module mocks -----------------------------------------------------------

// vi.mock factories are hoisted above the imports, so the mutable auth state
// must be created with vi.hoisted to be visible inside the factory.
const mockAuth = vi.hoisted(() => ({
  current: { isAdmin: true, role: 'admin' } as { isAdmin: boolean; role: string },
  refreshSession: vi.fn(),
}))

vi.mock('@/lib/api', () => {
  class ApiError extends Error {
    status: number
    body?: unknown
    constructor(message: string, status: number, body?: unknown) {
      super(message)
      this.name = 'ApiError'
      this.status = status
      this.body = body
    }
  }
  return {
    ApiError,
    api: { clients: { list: vi.fn().mockResolvedValue({items:[]}) }, selections: { list: vi.fn().mockResolvedValue({ items: [], references: {} }), save: vi.fn() },
      nodes: { cleanupStatus: vi.fn().mockResolvedValue({lastRun: "0001-01-01T00:00:00Z", removed:0, protected:0}) },
      config: { get: vi.fn(), save: vi.fn(), reload: vi.fn(), import: vi.fn() },
      entryKeys: { list: vi.fn() },
      system: { health: vi.fn(), restore: vi.fn() },
      auth: { session: vi.fn() },
    },
  }
})

vi.mock('@/lib/auth-context', () => ({
  useAuth: () => ({ ...mockAuth.current, refreshSession: mockAuth.refreshSession }),
}))

// The page renders inside AppShell; the chrome (sidebar + top bar) is not under
// test here, so null it out to keep the render focused and free of health
// polling / navigation.
vi.mock('@/components/app-sidebar', () => ({ AppSidebar: () => null }))
vi.mock('@/components/top-bar', () => ({ TopBar: () => null }))

vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn(), info: vi.fn() } }))

// Radix controls (Switch/Select/Slider) use ResizeObserver, absent in jsdom.
class ResizeObserverStub {
  observe() {}
  unobserve() {}
  disconnect() {}
}
vi.stubGlobal('ResizeObserver', ResizeObserverStub)
const originalScrollIntoView = HTMLElement.prototype.scrollIntoView
beforeEach(() => { HTMLElement.prototype.scrollIntoView = vi.fn() })
afterEach(() => { HTMLElement.prototype.scrollIntoView = originalScrollIntoView })

// ---- helpers ----------------------------------------------------------------

function renderPage() {
  return render(
    <I18nProvider>
      <SettingsPage />
    </I18nProvider>,
  )
}

it('opens settings with an unconfigured null alert rule list', async () => {
  vi.mocked(api.config.get).mockResolvedValue({ alerts: { enabled: false, url: '', rules: null } } as never)
  renderPage()
  expect(await screen.findByLabelText('Enable alerts')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Add rule' }))
  expect(screen.getByLabelText('Rule name')).toBeTruthy()
})

function saveButton(): HTMLButtonElement {
  return screen.getByRole('button', { name: /save changes/i }) as HTMLButtonElement
}

it('saves connection budgets and rejects invalid racing delay without losing edits', async () => {
  vi.mocked(api.config.get).mockResolvedValue({ connectTimeoutSeconds: 30, hedgeDelayMilliseconds: 0 } as never)
  vi.mocked(api.config.save).mockResolvedValue({ ok: true, requiresReload: false })
  renderPage()
  const budget = await screen.findByLabelText('Total connection budget (seconds)')
  const delay = screen.getByLabelText('Candidate race delay (milliseconds)')
  fireEvent.change(budget, { target: { value: '12' } })
  fireEvent.change(delay, { target: { value: '1' } })
  fireEvent.click(saveButton())
  expect(api.config.save).not.toHaveBeenCalled()
  expect((delay as HTMLInputElement).value).toBe('1')
  fireEvent.change(delay, { target: { value: '150' } })
  fireEvent.click(saveButton())
  await waitFor(() => expect(api.config.save).toHaveBeenCalledWith(expect.objectContaining({ connectTimeoutSeconds: 12, hedgeDelayMilliseconds: 150 })))
})

it('saves scoped outbound permissions and keeps failed edits for correction', async () => {
  vi.mocked(api.config.get).mockResolvedValue({ outbound: { proxyAllowedCIDRs: ['10.2.0.0/16'], fetchAllowedCIDRs: [] } } as never)
  vi.mocked(api.config.save).mockRejectedValueOnce(new ApiError('Invalid CIDR', 400))
  renderPage()
  const input = await screen.findByLabelText('Allowed private proxy networks')
  expect((input as HTMLTextAreaElement).value).toBe('10.2.0.0/16')
  fireEvent.change(input, { target: { value: 'invalid' } })
  fireEvent.click(saveButton())
  await waitFor(() => expect(toast.error).toHaveBeenCalled())
  expect((input as HTMLTextAreaElement).value).toBe('invalid')
  vi.mocked(api.config.save).mockResolvedValue({ ok: true, requiresReload: true })
  fireEvent.change(input, { target: { value: '10.2.0.0/16\n127.0.0.1/32' } })
  fireEvent.click(saveButton())
  await waitFor(() => expect(api.config.save).toHaveBeenLastCalledWith(expect.objectContaining({ outbound: { proxyDNS: '', fetchProxy: '', allowInsecureProxyTLS: false, proxyAllowedCIDRs: ['10.2.0.0/16', '127.0.0.1/32'], fetchAllowedCIDRs: [] } })))
  await waitFor(() => expect(screen.getByRole('status').textContent).toContain('Restart the Astroxy service'))
})

it('lets operators inspect outbound permissions without changing them', async () => {
  mockAuth.current = { isAdmin: false, role: 'operator' }
  vi.mocked(api.config.get).mockResolvedValue({ outbound: { proxyAllowedCIDRs: ['10.2.0.0/16'], fetchAllowedCIDRs: [] } } as never)
  renderPage()
  expect((await screen.findByLabelText('Allowed private proxy networks') as HTMLTextAreaElement).disabled).toBe(true)
  expect((screen.getByLabelText('Allowed private download networks') as HTMLTextAreaElement).disabled).toBe(true)
  expect((screen.getByRole('combobox', { name: 'Download proxy' }) as HTMLButtonElement).disabled).toBe(true)
  expect((screen.getByLabelText('Proxy server DNS (DoH)') as HTMLInputElement).disabled).toBe(true)
})

it('validates proxy DNS and preserves download routing and TLS policy on save', async () => {
  vi.mocked(api.config.get).mockResolvedValue({outbound:{proxyDNS:'https://1.1.1.1/dns-query',fetchProxy:'direct',allowInsecureProxyTLS:false,proxyAllowedCIDRs:[],fetchAllowedCIDRs:[]}} as never)
  vi.mocked(api.config.save).mockResolvedValue({ok:true,requiresReload:true})
  renderPage()
  const dns = await screen.findByLabelText('Proxy server DNS (DoH)')
  fireEvent.change(dns,{target:{value:'https://resolver.example/dns-query'}})
  fireEvent.click(saveButton())
  expect(api.config.save).not.toHaveBeenCalled()
  expect(dns.getAttribute('aria-invalid')).toBe('true')
  fireEvent.change(dns,{target:{value:'https://223.5.5.5/dns-query'}})
  fireEvent.click(saveButton())
  await waitFor(()=>expect(api.config.save).toHaveBeenCalledWith(expect.objectContaining({outbound:expect.objectContaining({proxyDNS:'https://223.5.5.5/dns-query',fetchProxy:'direct',allowInsecureProxyTLS:false})})))
})

it('saves a custom download proxy and preserves it on validation errors', async () => {
  vi.mocked(api.config.get).mockResolvedValue({outbound:{fetchProxy:'http://127.0.0.1:7890',proxyAllowedCIDRs:[],fetchAllowedCIDRs:[]}} as never)
  vi.mocked(api.config.save).mockResolvedValue({ok:true,requiresReload:true})
  renderPage()
  const input = await screen.findByLabelText('Download proxy URL')
  expect((input as HTMLInputElement).value).toBe('http://127.0.0.1:7890')
  fireEvent.change(input, {target:{value:'http://127.0.0.1:0'}})
  fireEvent.click(saveButton())
  expect(api.config.save).not.toHaveBeenCalled()
  expect((input as HTMLInputElement).value).toBe('http://127.0.0.1:0')
  fireEvent.change(input, {target:{value:'socks5://127.0.0.1:7891'}})
  fireEvent.click(saveButton())
  await waitFor(() => expect(api.config.save).toHaveBeenCalledWith(expect.objectContaining({outbound:expect.objectContaining({fetchProxy:'socks5://127.0.0.1:7891'})})))
  await waitFor(() => expect(screen.getByRole('status').textContent).toContain('Restart the Astroxy service'))
})

it('selects an online GeoIP provider and keeps the server restart requirement', async () => {
  vi.mocked(api.config.get).mockResolvedValue({ enableGeoIP: true, geoIPDatabase: 'maxmind' } as never)
  vi.mocked(api.config.save).mockResolvedValue({ ok: true, requiresReload: true })
  const previousScroll = HTMLElement.prototype.scrollIntoView
  HTMLElement.prototype.scrollIntoView = vi.fn()
  try {
    renderPage()
    const trigger = await screen.findByRole('combobox', { name: 'GeoIP source' })
    expect((trigger as HTMLButtonElement).disabled).toBe(false)
    fireEvent.keyDown(trigger, { key: 'ArrowDown' })
    fireEvent.click(await screen.findByRole('option', { name: 'IP2Location.io' }))
    expect(screen.getByRole('link', { name: 'IP Geolocation by IP2Location.io' }).getAttribute('href')).toBe('https://www.ip2location.io/')
    expect(screen.getByText(/Provider rate limits apply/)).toBeTruthy()
    fireEvent.click(saveButton())
    await waitFor(() => expect(api.config.save).toHaveBeenCalledWith(expect.objectContaining({ geoIPDatabase: 'ip2location' })))
    await waitFor(() => expect(saveButton().disabled).toBe(true))
    expect(screen.getByRole('status').textContent).toContain('Restart the Astroxy service')
    fireEvent.keyDown(trigger, { key: 'ArrowDown' })
    fireEvent.click(await screen.findByRole('option', { name: 'IPinfo' }))
    const section = screen.getByRole('heading', { name: 'GeoIP' }).closest('section')!
    fireEvent.click(within(section as HTMLElement).getByRole('button', { name: 'Discard edits' }))
    expect(trigger.textContent).toContain('IP2Location.io')
    expect(api.config.save).toHaveBeenCalledOnce()
  } finally {
    HTMLElement.prototype.scrollIntoView = previousScroll
  }
})

it('saves a region preference when GeoIP is off and discards edits back to the saved preference', async () => {
  vi.mocked(api.config.get).mockResolvedValue({ enableGeoIP: false, preferredRegions: '' } as never)
  vi.mocked(api.config.save).mockResolvedValue({ ok: true, requiresReload: false })
  const previousScroll = HTMLElement.prototype.scrollIntoView
  HTMLElement.prototype.scrollIntoView = vi.fn()
  try {
    renderPage()
    const trigger = await screen.findByRole('combobox', { name: 'Preferred regions' })
    expect(trigger.textContent).toContain('Any')
    expect((trigger as HTMLButtonElement).disabled).toBe(false)
    fireEvent.keyDown(trigger, { key: 'ArrowDown' })
    expect(await screen.findByRole('option', { name: 'Oceania' })).toBeTruthy()
    expect(screen.getByRole('option', { name: 'Other' })).toBeTruthy()
    fireEvent.click(screen.getByRole('option', { name: 'Europe' }))
    fireEvent.click(saveButton())
    await waitFor(() => expect(api.config.save).toHaveBeenCalledWith(expect.objectContaining({ preferredRegions: 'Europe', enableGeoIP: false })))
    await waitFor(() => expect(saveButton().disabled).toBe(true))
    fireEvent.keyDown(trigger, { key: 'ArrowDown' })
    fireEvent.click(await screen.findByRole('option', { name: 'Oceania' }))
    expect(trigger.textContent).toContain('Oceania')
    expect(saveButton().disabled).toBe(false)
    const section = screen.getByRole('heading', { name: 'Load Balancing' }).closest('section')!
    fireEvent.click(within(section as HTMLElement).getByRole('button', { name: 'Discard edits' }))
    expect(trigger.textContent).toContain('Europe')
    expect(saveButton().disabled).toBe(true)
    expect(api.config.save).toHaveBeenCalledTimes(1)
    expect(screen.queryByText('Restart required')).toBeNull()
  } finally {
    HTMLElement.prototype.scrollIntoView = previousScroll
  }
})

it('keeps edits made during a save pending after the earlier request succeeds', async () => {
  vi.mocked(api.config.get).mockResolvedValue({ systemName: 'Original' } as never)
  let finish!: (value: Awaited<ReturnType<typeof api.config.save>>) => void
  vi.mocked(api.config.save).mockReturnValue(new Promise((resolve) => { finish = resolve }))
  renderPage()
  const input = await screen.findByLabelText('System name')
  fireEvent.change(input, { target: { value: 'Submitted' } })
  fireEvent.click(saveButton())
  await waitFor(() => expect(api.config.save).toHaveBeenCalledWith(expect.objectContaining({ systemName: 'Submitted' })))
  fireEvent.change(input, { target: { value: 'Still editing' } })
  await act(async () => { finish({ ok: true, requiresReload: false }) })
  expect((input as HTMLInputElement).value).toBe('Still editing')
  expect(saveButton().disabled).toBe(false)
})

it('sends an explicit empty token when an admin disables the subscription feed', async () => {
  vi.mocked(api.config.get).mockResolvedValue({ subToken: 'old-token' } as never)
  vi.mocked(api.config.save).mockResolvedValue({ ok: true, requiresReload: false })
  renderPage()
  const input = await screen.findByLabelText('Subscription token')
  fireEvent.change(input, { target: { value: '' } })
  fireEvent.click(saveButton())
  await waitFor(() => expect(api.config.save).toHaveBeenCalledWith(expect.objectContaining({ subToken: '' })))
})

// Exposes the exact state change LanguageSwitcher performs (setLocale) so a
// locale switch can be driven without opening the Radix dropdown.
function LocaleProbe() {
  const { setLocale } = useI18n()
  return <button onClick={() => setLocale('zh-CN')}>switch-locale</button>
}

beforeEach(() => {
  // resetAllMocks (not clearAllMocks) so a mockResolvedValue from a previous
  // test does not leak its implementation into the next one.
  vi.resetAllMocks()
  vi.mocked(api.selections.list).mockResolvedValue({ items: [], references: {} })
 vi.mocked(api.clients.list).mockResolvedValue({items:[]})
  // Force English so text assertions are stable regardless of the browser
  // language jsdom reports.
  localStorage.setItem('ep_locale', 'en')
  mockAuth.current = { isAdmin: true, role: 'admin' }
  vi.mocked(api.entryKeys.list).mockResolvedValue({ keys: [] })
  vi.mocked(api.system.health).mockResolvedValue({ ok: true, listener: { http: false, socks: false, mixed_ports: [] } })
  mockAuth.refreshSession.mockResolvedValue(undefined)
})

it('enables a single mixed port and distinguishes saved settings from bound ports', async () => {
  vi.mocked(api.config.get).mockResolvedValue({ enableMultiPort: false, httpPort: 0, socksPort: 0 } as never)
  vi.mocked(api.config.save).mockResolvedValue({ ok: true, requiresReload: true })
  renderPage()
  const toggle = await screen.findByRole('switch', { name: 'Multi-port' })
  expect((toggle as HTMLButtonElement).disabled).toBe(false)
  fireEvent.click(toggle)
  fireEvent.change(screen.getByLabelText('Port range start'), { target: { value: '10001' } })
  fireEvent.change(screen.getByLabelText('Port range end'), { target: { value: '10001' } })
  fireEvent.click(saveButton())
  await waitFor(() => expect(api.config.save).toHaveBeenCalledWith(expect.objectContaining({ enableMultiPort: true, portRangeStart: 10001, portRangeEnd: 10001 })))
  await waitFor(() => expect(saveButton().disabled).toBe(true))
  expect(screen.getByRole('status').textContent).toContain('Restart the Astroxy service')
  expect(screen.getByText('No range ports are listening')).toBeTruthy()
  vi.mocked(api.system.health).mockResolvedValue({ ok: true, listener: { http: true, socks: true, mixed_ports: [10001] } })
  fireEvent.click(screen.getByRole('button', { name: 'Refresh listener status' }))
  expect(await screen.findByText('Active range ports: 10001')).toBeTruthy()
})

it.each([
  ['10000.5', '10002', 'Enter a whole-number port from 1 to 65535'],
  ['0', '10002', 'Enter a whole-number port from 1 to 65535'],
  ['10002', '10000', 'End port must be at least the start port'],
  ['8080', '8081', 'Choose a range that excludes the dedicated HTTP and SOCKS5 ports'],
])('rejects invalid mixed range %s–%s without losing edits', async (start, end, message) => {
  vi.mocked(api.config.get).mockResolvedValue({ enableMultiPort: true, httpPort: 8080, socksPort: 1080 } as never)
  renderPage()
  fireEvent.change(await screen.findByLabelText('Port range start'), { target: { value: start } })
  fireEvent.change(screen.getByLabelText('Port range end'), { target: { value: end } })
  fireEvent.click(saveButton())
  expect((await screen.findAllByText(message)).length).toBeGreaterThan(0)
  expect(api.config.save).not.toHaveBeenCalled()
  expect((screen.getByLabelText('Port range start') as HTMLInputElement).value).toBe(start)
})

afterEach(() => {
  cleanup()
  localStorage.clear()
})

// ---- R33: load failure must not present editable defaults -------------------

it('R33: failed config load hides the form and shows a blocking error + retry', async () => {
  vi.mocked(api.config.get).mockRejectedValue(new ApiError('backend unreachable', 0))

  renderPage()

  expect(await screen.findByText('Failed to load configuration')).toBeTruthy()
  expect(screen.getByRole('button', { name: /retry/i })).toBeTruthy()
  // No editable fields are rendered from the (fake) default values …
  expect(screen.queryByLabelText('System name')).toBeNull()
  // … and the only Save affordance is disabled (no baseline to diff against).
  expect(saveButton().disabled).toBe(true)
})

it('R33: successful config load renders the form; Save enables after an edit', async () => {
  vi.mocked(api.config.get).mockResolvedValue({} as never)

  renderPage()

  const input = (await screen.findByLabelText('System name')) as HTMLInputElement
  await waitFor(() => expect(input.value).toBe('Astroxy'))
  expect(saveButton().disabled).toBe(true)

  fireEvent.change(input, { target: { value: 'Astroxy Renamed' } })
  await waitFor(() => expect(saveButton().disabled).toBe(false))
})

it('R33: retry after a failed load re-fetches and then renders the form', async () => {
  vi.mocked(api.config.get)
    .mockRejectedValueOnce(new ApiError('backend unreachable', 0))
    .mockResolvedValueOnce({} as never)

  renderPage()

  const retry = await screen.findByRole('button', { name: /retry/i })
  fireEvent.click(retry)

  expect(await screen.findByLabelText('System name')).toBeTruthy()
  expect(screen.queryByText('Failed to load configuration')).toBeNull()
})

// ---- R36: role gating + entry-keys permission vs empty ----------------------

it('R36: a viewer gets a disabled, read-only settings form', async () => {
  mockAuth.current = { isAdmin: false, role: 'viewer' }
  vi.mocked(api.config.get).mockResolvedValue({} as never)

  renderPage()

  await screen.findByLabelText('System name')
  const fieldset = document.querySelector('fieldset')
  expect(fieldset).not.toBeNull()
  expect(fieldset!.disabled).toBe(true)
  expect(screen.getByText(/read-only/i)).toBeTruthy()
  expect(saveButton().disabled).toBe(true)
  // Non-admins do not get the key-management UI at all.
  expect(screen.queryByText('No API keys configured')).toBeNull()
})

it('R36: an operator may edit but not manage keys', async () => {  mockAuth.current = { isAdmin: false, role: 'operator' }
  vi.mocked(api.config.get).mockResolvedValue({} as never)

  renderPage()

  const input = (await screen.findByLabelText('System name')) as HTMLInputElement
  expect(document.querySelector('fieldset')!.disabled).toBe(false)
  fireEvent.change(input, { target: { value: 'Renamed' } })
  await waitFor(() => expect(saveButton().disabled).toBe(false))
  expect(screen.getByText('You do not have permission to manage API keys')).toBeTruthy()
  expect(screen.getByText('Only administrators can view or change the subscription token.')).toBeTruthy()
  expect(screen.queryByLabelText('Subscription token')).toBeNull()
})

it('R36: an entry-keys 403 renders a permission state, not "no keys configured"', async () => {
  vi.mocked(api.config.get).mockResolvedValue({} as never)
  vi.mocked(api.entryKeys.list).mockRejectedValue(new ApiError('forbidden', 403))

  renderPage()
  await screen.findByLabelText('System name')

  expect(await screen.findByText('You do not have permission to manage API keys')).toBeTruthy()
  expect(screen.queryByText('No API keys configured')).toBeNull()
})

it('R36: an entry-keys load failure is distinct from an empty key list', async () => {
  vi.mocked(api.config.get).mockResolvedValue({} as never)
  vi.mocked(api.entryKeys.list).mockRejectedValue(new ApiError('boom', 500))

  renderPage()
  await screen.findByLabelText('System name')

  expect(await screen.findByText('Failed to load API keys')).toBeTruthy()
  expect(screen.queryByText('No API keys configured')).toBeNull()
})

it('R36: a genuinely empty key list still renders the empty state', async () => {
  vi.mocked(api.config.get).mockResolvedValue({} as never)
  vi.mocked(api.entryKeys.list).mockResolvedValue({ keys: [] })

  renderPage()
  await screen.findByLabelText('System name')

  expect(await screen.findByText('No API keys configured')).toBeTruthy()
  expect(screen.queryByText('You do not have permission to manage API keys')).toBeNull()
})

// ---- R33 regression: a locale switch must not discard unsaved edits ---------

it('R33: switching language preserves unsaved edits and does not refetch config', async () => {
  vi.mocked(api.config.get).mockResolvedValue({} as never)

  render(
    <I18nProvider>
      <SettingsPage />
      <LocaleProbe />
    </I18nProvider>,
  )

  const input = (await screen.findByLabelText('System name')) as HTMLInputElement
  fireEvent.change(input, { target: { value: 'Renamed' } })
  await waitFor(() => expect(saveButton().disabled).toBe(false))
  expect(api.config.get).toHaveBeenCalledTimes(1)
  // Hold the DOM node: after the locale switch the button's text is translated,
  // so it can no longer be found by its English name.
  const save = saveButton()

  fireEvent.click(screen.getByRole('button', { name: 'switch-locale' }))

  // The locale change re-renders the page; the edit and the dirty state must
  // survive (previously the load effect was keyed on `t`, so it re-ran and
  // reset settings/baseline/changedFields).
  await waitFor(() => expect(input.value).toBe('Renamed'))
  expect(save.disabled).toBe(false)
  expect(api.config.get).toHaveBeenCalledTimes(1)
})

it('keeps a pending restart visible after loading and reapplying settings', async () => {
  vi.mocked(api.config.get).mockResolvedValue({ requiresReload: true } as never)
  vi.mocked(api.config.reload).mockResolvedValue({ ok: true, requiresReload: true })
  renderPage()
  const button = await screen.findByRole('button', { name: 'Reapply configuration' })
  await waitFor(() => expect((button as HTMLButtonElement).disabled).toBe(false))
  fireEvent.click(button)
  await waitFor(() => expect(api.config.reload).toHaveBeenCalledTimes(1))
  expect(screen.getByRole('status').textContent).toContain('Restart the Astroxy service')
  expect(screen.getByText('Restart required')).toBeTruthy()
})

it('clears the restart state only when the server confirms it is applied', async () => {
  vi.mocked(api.config.get).mockResolvedValue({ requiresReload: true } as never)
  vi.mocked(api.config.reload).mockResolvedValue({ ok: true, requiresReload: false })
  renderPage()
  const button = await screen.findByRole('button', { name: 'Reapply configuration' })
  await waitFor(() => expect((button as HTMLButtonElement).disabled).toBe(false))
  fireEvent.click(button)
  await waitFor(() => expect(screen.queryByText('Restart required')).toBeNull())
  expect(screen.queryByRole('status')).toBeNull()
})

it('saves distributor settings with both listeners disabled', async () => {
  vi.mocked(api.config.get).mockResolvedValue({ mode: 'distributor', httpPort: 0, socksPort: 0 } as never)
  vi.mocked(api.config.save).mockResolvedValue({ ok: true, requiresReload: false })
  renderPage()
  const input = await screen.findByLabelText('System name')
  fireEvent.change(input, { target: { value: 'Distributor' } })
  fireEvent.click(saveButton())
  await waitFor(() => expect(api.config.save).toHaveBeenCalledTimes(1))
  expect(api.config.save).toHaveBeenCalledWith(expect.objectContaining({ httpPort: 0, socksPort: 0, mode: 'distributor' }))
})

it('saves proxy settings with a single enabled listener', async () => {
  vi.mocked(api.config.get).mockResolvedValue({ mode: 'proxy', httpPort: 8080, socksPort: 0 } as never)
  vi.mocked(api.config.save).mockResolvedValue({ ok: true, requiresReload: false })
  renderPage()
  const input = await screen.findByLabelText('System name')
  fireEvent.change(input, { target: { value: 'HTTP only' } })
  fireEvent.click(saveButton())
  await waitFor(() => expect(api.config.save).toHaveBeenCalledTimes(1))
  expect(api.config.save).toHaveBeenCalledWith(expect.objectContaining({ httpPort: 8080, socksPort: 0 }))
})

it.each([[86400, 120], [5, 120]])('preserves a supported check interval %d and timeout %d when saving other settings', async (interval, timeout) => {
  vi.mocked(api.config.get).mockResolvedValue({ healthCheckInterval: interval, healthCheckTimeout: timeout } as never)
  vi.mocked(api.config.save).mockResolvedValue({ ok: true, requiresReload: false })
  renderPage()
  const input = await screen.findByLabelText('System name')
  fireEvent.change(input, { target: { value: 'Custom schedule' } })
  fireEvent.click(saveButton())
  await waitFor(() => expect(api.config.save).toHaveBeenCalledWith(expect.objectContaining({ healthCheckInterval: interval, healthCheckTimeout: timeout })))
})

it('rejects fractional seconds instead of silently truncating the saved value', async () => {
  vi.mocked(api.config.get).mockResolvedValue({} as never)
  renderPage()
  const input = await screen.findByLabelText('Check interval')
  fireEvent.change(input, { target: { value: '2.5' } })
  fireEvent.click(saveButton())
  expect(api.config.save).not.toHaveBeenCalled()
  const error = screen.getByText('Enter a positive whole number of seconds for the check interval', { selector: 'p' })
  expect(input.getAttribute('aria-describedby')).toContain(error.id)
})


it('refreshes the key list after importing a configuration', async () => {
  vi.mocked(api.config.get).mockResolvedValue({} as never)
  vi.mocked(api.entryKeys.list).mockResolvedValue({ keys: [{ name: 'original-client', key: 'original-value' }] })
  vi.mocked(api.config.import).mockResolvedValue({ ok: true, reloadRequired: false })
  renderPage()
  await screen.findByLabelText('System name')
  await screen.findByText('original-client')
  vi.mocked(api.entryKeys.list).mockResolvedValue({ keys: [{ name: 'imported-client', key: 'imported-value' }] })
  const file = new File(['entry: {}'], 'review.yaml', { type: 'text/yaml' })
  Object.defineProperty(file, 'text', { value: async () => 'entry: {}' })
  fireEvent.change(document.querySelector('input[accept*=".yaml"]')!, { target: { files: [file] } })
  fireEvent.click(await screen.findByRole('button', { name: 'Replace config' }))
  await waitFor(() => expect(api.config.import).toHaveBeenCalledWith('entry: {}'))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(await screen.findByText('imported-client')).toBeTruthy()
  expect(screen.queryByText('original-client')).toBeNull()
})

it('rejects an oversized restore before uploading', async () => {
  vi.mocked(api.config.get).mockResolvedValue({} as never)
  renderPage()
  await screen.findByLabelText('System name')
  const file = new File(['snapshot'], 'too-large.db')
  Object.defineProperty(file, 'size', { value: 256 * 1024 * 1024 + 1 })
  fireEvent.change(document.querySelector('input[accept*=".db"]')!, { target: { files: [file] } })
  expect(toast.error).toHaveBeenCalledWith('Snapshot exceeds 256 MiB. Choose a smaller backup or use a planned offline restore.')
  expect(api.system.restore).not.toHaveBeenCalled()
  expect(screen.queryByRole('alertdialog')).toBeNull()
})

it('keeps a pending or failed restore open and revalidates the restored identity on success', async () => {
  vi.mocked(api.config.get).mockResolvedValue({} as never)
  let fail!: (error: Error) => void
  vi.mocked(api.system.restore).mockReturnValueOnce(new Promise((_, reject) => { fail = reject }))
  renderPage()
  await screen.findByLabelText('System name')
  const file = new File(['snapshot'], 'restore.db')
  fireEvent.change(document.querySelector('input[accept*=".db"]')!, { target: { files: [file] } })
  const dialog = screen.getByRole('alertdialog')
  const confirm = within(dialog).getByRole('button', { name: 'Restore database' }) as HTMLButtonElement
  fireEvent.click(confirm)
  expect(confirm.disabled).toBe(true)
  fireEvent.click(confirm)
  fireEvent.keyDown(dialog, { key: 'Escape' })
  expect(screen.getByRole('alertdialog')).toBeTruthy()
  expect(api.system.restore).toHaveBeenCalledTimes(1)
  await act(async () => { fail(new Error('safety copy unavailable')) })
  expect(screen.getByRole('alertdialog')).toBeTruthy()
  expect(confirm.disabled).toBe(false)
  expect(mockAuth.refreshSession).not.toHaveBeenCalled()
  vi.mocked(api.system.restore).mockResolvedValue({ ok: true, reloadRequired: true, restoredAt: '2026-11-09T00:00:00Z' })
  fireEvent.click(confirm)
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(mockAuth.refreshSession).toHaveBeenCalledOnce()
  expect(screen.getByRole('status').textContent).toContain('Restart the Astroxy service')
})

it('keeps the import confirmation open while the replacement request is running', async () => {
  vi.mocked(api.config.get).mockResolvedValue({} as never)
  let fail!: (error: Error) => void
  vi.mocked(api.config.import).mockReturnValue(new Promise((_, reject) => { fail = reject }))
  renderPage()
  await screen.findByLabelText('System name')
  const file = new File(['entry: {}'], 'review.yaml')
  Object.defineProperty(file, 'text', { value: async () => 'entry: {}' })
  fireEvent.change(document.querySelector('input[accept*=".yaml"]')!, { target: { files: [file] } })
  const confirm = await screen.findByRole('button', { name: 'Replace config' })
  fireEvent.click(confirm)
  fireEvent.keyDown(screen.getByRole('alertdialog'), { key: 'Escape' })
  expect(screen.getByRole('alertdialog')).toBeTruthy()
  fireEvent.click(confirm)
  expect(api.config.import).toHaveBeenCalledTimes(1)
  await act(async () => { fail(new Error('disk full')) })
  expect(screen.getByRole('alertdialog')).toBeTruthy()
  expect((confirm as HTMLButtonElement).disabled).toBe(false)
})


it('saves cleanup settings and rejects a cleared failure count', async () => {
  vi.mocked(api.config.get).mockResolvedValue({ cleanup: { enabled: true, failures: 3, afterSeconds: 1800, cooldownSeconds: 86400 } } as never)
  vi.mocked(api.config.save).mockResolvedValue({ ok: true, requiresReload: false })
  renderPage()
  const count = await screen.findByLabelText('Consecutive failures')
  fireEvent.change(count, { target: { value: '' } })
  fireEvent.click(saveButton())
  expect(count.getAttribute('aria-invalid')).toBe('true')
  expect(document.getElementById(count.getAttribute('aria-describedby')!)?.textContent).toContain('Enter an integer from 2 to 100')
  expect(api.config.save).not.toHaveBeenCalled()
  fireEvent.change(count, { target: { value: '4' } })
  fireEvent.change(screen.getByLabelText('Failure observation window (seconds)'), { target: { value: '3600' } })
  fireEvent.click(saveButton())
  await waitFor(() => expect(api.config.save).toHaveBeenCalledWith(expect.objectContaining({ cleanup: { enabled: true, failures: 4, afterSeconds: 3600, cooldownSeconds: 86400, offlineGraceSeconds: 0 } })))
})

it('requires explicit offline cleanup grace and preserves an invalid draft', async () => {
  vi.mocked(api.config.get).mockResolvedValue({} as never)
  vi.mocked(api.config.save).mockResolvedValue({ ok: true, requiresReload: false })
  renderPage()
  const grace = await screen.findByLabelText('Offline probe cleanup grace (seconds)')
  expect((grace as HTMLInputElement).value).toBe('0')
  fireEvent.change(grace, { target: { value: '45' } })
  fireEvent.click(saveButton())
  expect(grace.getAttribute('aria-invalid')).toBe('true')
  expect(api.config.save).not.toHaveBeenCalled()
  expect((grace as HTMLInputElement).value).toBe('45')
  fireEvent.change(grace, { target: { value: '86400' } })
  fireEvent.click(saveButton())
  await waitFor(() => expect(api.config.save).toHaveBeenCalledWith(expect.objectContaining({ cleanup: expect.objectContaining({ offlineGraceSeconds: 86400 }) })))
})

it('loads and saves subscription metadata and rejects fractional intervals', async () => {
 vi.mocked(api.config.get).mockResolvedValue({ subscription: { title: 'Tokyo', updateIntervalHours: 12 } } as never)
 vi.mocked(api.config.save).mockResolvedValue({ ok: true, requiresReload: false })
 renderPage()
 const name = await screen.findByLabelText('Subscription name')
 const interval = screen.getByLabelText('Update interval (hours)')
 expect((name as HTMLInputElement).value).toBe('Tokyo')
 fireEvent.change(name, { target: { value: 'Japan' } })
 fireEvent.change(interval, { target: { value: '1.5' } })
 fireEvent.click(saveButton())
 expect(api.config.save).not.toHaveBeenCalled()
 fireEvent.change(interval, { target: { value: '6' } })
 fireEvent.click(saveButton())
 await waitFor(() => expect(api.config.save).toHaveBeenCalledWith(expect.objectContaining({ subscription: { title: 'Japan', updateIntervalHours: 6 } })))
})
