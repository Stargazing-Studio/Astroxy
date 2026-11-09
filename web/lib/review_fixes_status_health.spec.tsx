import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import { I18nProvider } from '@/lib/i18n'
import { api } from '@/lib/api'
import { AppSidebar } from '@/components/app-sidebar'
import { useHealthStatus } from '@/hooks/use-health'
import LoginPage from '@/app/page'

// ---- module mocks -----------------------------------------------------------

const mockAuth = vi.hoisted(() => ({
  current: {
    isAdmin: true,
    role: 'admin',
    login: vi.fn(),
    login2FA: vi.fn(),
    logout: vi.fn(),
  },
}))

vi.mock('@/lib/api', () => {
  class ApiError extends Error {
    status: number
    constructor(message: string, status: number) {
      super(message)
      this.name = 'ApiError'
      this.status = status
    }
  }
  return {
    ApiError,
    api: {
      system: { health: vi.fn() },
      auth: { session: vi.fn() },
    },
  }
})

vi.mock('@/lib/auth-context', () => ({
  useAuth: () => mockAuth.current,
}))

vi.mock('next/navigation', () => ({
  usePathname: () => '/dashboard',
  useRouter: () => ({ push: vi.fn(), replace: vi.fn(), prefetch: vi.fn() }),
}))

// Radix (Sheet/Dialog) uses ResizeObserver, absent in jsdom.
class ResizeObserverStub {
  observe() {}
  unobserve() {}
  disconnect() {}
}
vi.stubGlobal('ResizeObserver', ResizeObserverStub)

// ---- helpers ----------------------------------------------------------------

function renderWithI18n(node: React.ReactNode) {
  return render(<I18nProvider>{node}</I18nProvider>)
}

beforeEach(() => {
  vi.resetAllMocks()
  localStorage.setItem('ep_locale', 'en')
  vi.mocked(api.auth.session).mockResolvedValue({ authenticated: false } as never)
})

afterEach(() => {
  cleanup()
  localStorage.clear()
})

// ---- R34: online status must derive from the real health query --------------

it('R34: sidebar reports the backend offline when /api/health fails', async () => {
  vi.mocked(api.system.health).mockRejectedValue(new Error('backend unreachable'))

  renderWithI18n(<AppSidebar />)

  expect(await screen.findByText('System Offline')).toBeTruthy()
  expect(screen.queryByText('System Online')).toBeNull()
})

it('R34: sidebar reports the backend online when /api/health succeeds', async () => {
  vi.mocked(api.system.health).mockResolvedValue({} as never)

  renderWithI18n(<AppSidebar />)

  expect(await screen.findByText('System Online')).toBeTruthy()
  expect(screen.queryByText('System Offline')).toBeNull()
})

it('R34: the login page backend status also derives from /api/health', async () => {
  vi.mocked(api.system.health).mockRejectedValue(new Error('backend unreachable'))

  renderWithI18n(<LoginPage />)

  expect(await screen.findByText('Backend unreachable')).toBeTruthy()
  expect(screen.queryByText('Backend connected')).toBeNull()
})

// ---- R34: one shared poll app-wide, not one per consumer --------------------

function HealthProbe() {
  const health = useHealthStatus()
  return <span data-testid="probe">{health}</span>
}

it('R34: multiple health consumers share a single poll', async () => {
  vi.mocked(api.system.health).mockResolvedValue({} as never)

  renderWithI18n(
    <>
      <AppSidebar />
      <HealthProbe />
      <HealthProbe />
    </>,
  )

  await waitFor(() => expect(screen.getAllByTestId('probe')[0].textContent).toBe('online'))
  // Three subscriptions (sidebar + 2 probes) still produce exactly one request.
  expect(api.system.health).toHaveBeenCalledTimes(1)
})
