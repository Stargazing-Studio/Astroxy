import { cleanup, fireEvent, render, screen } from '@testing-library/react'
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
