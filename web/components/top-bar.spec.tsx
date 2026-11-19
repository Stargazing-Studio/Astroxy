import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { toast } from 'sonner'
import { getWSClient } from '@/lib/api'
import { TopBar } from './top-bar'

const ws = vi.hoisted(() => ({ retry: vi.fn() }))
vi.mock('@/lib/api', () => ({ getWSClient: () => ws }))
vi.mock('@/lib/auth-context', () => ({ useAuth: () => ({ username: 'alice', role: 'viewer', logout: vi.fn() }) }))
vi.mock('@/lib/i18n', () => ({ useI18n: () => ({ t: (key: string) => key, locale: 'en' }) }))
vi.mock('@/hooks/use-health', () => ({ useHealthStatus: () => 'online' }))
vi.mock('@/components/theme-toggle', () => ({ ThemeToggle: () => null }))
vi.mock('@/components/language-switcher', () => ({ LanguageSwitcher: () => null }))
vi.mock('next/navigation', () => ({ useRouter: () => ({ push: vi.fn() }) }))
vi.mock('sonner', () => ({ toast: { error: vi.fn(), success: vi.fn(), dismiss: vi.fn() } }))
afterEach(() => { cleanup(); vi.clearAllMocks() })

it('shows stopped live updates and retries while refreshing missed data', () => {
  const refresh = vi.fn()
  window.addEventListener('app:refresh', refresh)
  const { unmount } = render(<TopBar title="Dashboard" />)
  fireEvent(window, new Event('ws:disconnected'))
  expect(toast.error).toHaveBeenCalledWith('topbar.liveUpdatesStopped', expect.objectContaining({ duration: Infinity }))
  const options = vi.mocked(toast.error).mock.calls[0][1]
  expect(options?.action).toMatchObject({ label: 'topbar.liveUpdatesRetry' })
  const action = options?.action
  if (!action || typeof action !== 'object' || !('onClick' in action)) throw new Error('Retry action missing')
  render(<button onClick={action.onClick}>Reconnect</button>)
  fireEvent.click(screen.getByRole('button', { name: 'Reconnect' }))
  expect(getWSClient().retry).toHaveBeenCalledOnce()
  expect(refresh).toHaveBeenCalledOnce()
  fireEvent(window, new Event('ws:connected'))
  expect(toast.dismiss).toHaveBeenCalledWith('live-updates-stopped')
  unmount()
  fireEvent(window, new Event('ws:disconnected'))
  expect(toast.error).toHaveBeenCalledOnce()
  window.removeEventListener('app:refresh', refresh)
})


it('keeps refresh busy until requests finish and reports partial failure', async () => {
  let finish!: (ok: boolean) => void
  const pending = new Promise<boolean>((resolve) => { finish = resolve })
  const register = (event: Event) => (event as CustomEvent).detail.waitUntil(pending)
  window.addEventListener('app:refresh', register)
  try {
    render(<TopBar title="Dashboard" />)
    expect(screen.queryByText('topbar.updated')).toBeNull()
    const button = screen.getByRole('button', { name: 'common.refresh' }) as HTMLButtonElement
    fireEvent.click(button)
    expect(button.disabled).toBe(true)
    expect(toast.success).not.toHaveBeenCalled()
    await act(async () => { finish(false); await pending })
    expect(button.disabled).toBe(false)
    expect(toast.error).toHaveBeenCalledWith('topbar.refreshPartial', expect.anything())
    expect(toast.success).not.toHaveBeenCalled()
    expect(screen.queryByText('topbar.updated')).toBeNull()
  } finally { window.removeEventListener('app:refresh', register) }
})

it('shows the manual refresh time only after all registered requests succeed', async () => {
  const register = (event: Event) => (event as CustomEvent).detail.waitUntil(Promise.resolve(true))
  window.addEventListener('app:refresh', register)
  try {
    render(<TopBar title="Dashboard" />)
    expect(screen.queryByText('topbar.updated')).toBeNull()
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'common.refresh' })) })
    expect(screen.getByText('topbar.updated')).toBeTruthy()
    expect(toast.success).toHaveBeenCalledWith('topbar.refreshSuccess', expect.anything())
  } finally { window.removeEventListener('app:refresh', register) }
})
