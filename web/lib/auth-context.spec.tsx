import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { AuthProvider, RequireAuth, useAuth } from './auth-context'
import { api, ApiError, getWSClient } from './api'
import { getSession, setSession } from './session'

const mockWS = vi.hoisted(() => ({ onAuthStale: undefined as (() => void) | undefined, syncSession: vi.fn() }))
const navigation = vi.hoisted(() => ({ replace: vi.fn() }))
vi.mock('next/navigation', () => ({ useRouter: () => navigation, usePathname: () => '/settings/' }))
vi.mock('@/lib/i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('@/lib/api', () => ({ getWSClient: () => mockWS, ApiError: class extends Error {}, api: { auth: { session: vi.fn(), logout: vi.fn(), login: vi.fn() } } }))

function SessionActions() {
  const auth = useAuth()
  return <><button onClick={() => { void auth.logout() }}>Log out</button><button onClick={() => { void auth.login('viewer', 'test', false) }}>Log in</button><output>{auth.isAuthenticated ? 'signed in' : 'signed out'}</output><output aria-label="Role">{auth.role}</output></>
}

beforeEach(() => {
  vi.resetAllMocks()
  setSession({ token: 'test-session', expiry: Date.now() + 60000, remembered: false })
  vi.mocked(api.auth.session).mockResolvedValue({ authenticated: true, expires_at: new Date(Date.now() + 60000).toISOString(), username: 'admin', role: 'admin' })
  vi.mocked(api.auth.logout).mockResolvedValue({ ok: true })
  vi.mocked(api.auth.login).mockResolvedValue({ token: 'new-session', expires_at: new Date(Date.now() + 60000).toISOString() })
})
afterEach(() => { cleanup(); localStorage.clear(); vi.useRealTimers(); vi.restoreAllMocks() })

it('applies websocket permission changes and preserves identity through temporary outages', async () => {
  render(<AuthProvider><SessionActions /></AuthProvider>)
  await screen.findByText('signed in')
  vi.mocked(api.auth.session).mockResolvedValue({ authenticated: true, username: 'admin', role: 'viewer', expires_at: new Date(Date.now() + 60000).toISOString() })
  await act(async () => { getWSClient().onAuthStale?.() })
  expect(screen.getByLabelText('Role').textContent).toBe('viewer')
  vi.mocked(api.auth.session).mockRejectedValueOnce(Object.assign(new ApiError('unavailable', 503), { status: 503 }))
  await act(async () => { getWSClient().onAuthStale?.() })
  expect(getSession()?.token).toBe('test-session')
  expect(screen.getByLabelText('Role').textContent).toBe('')
  await act(async () => { getWSClient().onAuthStale?.() })
  expect(screen.getByLabelText('Role').textContent).toBe('viewer')
})

it.each([401, 403])('ends the session when websocket revalidation returns %d', async status => {
  render(<AuthProvider><SessionActions /></AuthProvider>)
  await screen.findByText('signed in')
  vi.mocked(api.auth.session).mockRejectedValue(Object.assign(new ApiError('revoked', status), { status }))
  await act(async () => { getWSClient().onAuthStale?.() })
  expect(getSession()).toBeNull()
  expect(screen.getByText('signed out')).toBeTruthy()
})

it('refreshes roles on focus and shares overlapping session checks', async () => {
  render(<AuthProvider><SessionActions /></AuthProvider>)
  await screen.findByText('signed in')
  let finish!: (value: Awaited<ReturnType<typeof api.auth.session>>) => void
  vi.mocked(api.auth.session).mockReturnValue(new Promise(resolve => { finish = resolve }))
  fireEvent.focus(window)
  fireEvent.focus(window)
  expect(api.auth.session).toHaveBeenCalledTimes(2)
  await act(async () => { finish({ authenticated: true, username: 'admin', role: 'viewer', expires_at: new Date(Date.now() + 60000).toISOString() }) })
  expect(screen.getByLabelText('Role').textContent).toBe('viewer')
})

it('refreshes permissions periodically while the page is visible', async () => {
  vi.useFakeTimers()
  vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('visible')
  setSession({ token: 'test-session', expiry: Date.now() + 600000, remembered: false })
  vi.mocked(api.auth.session).mockResolvedValue({ authenticated: true, username: 'admin', role: 'admin', expires_at: new Date(Date.now() + 600000).toISOString() })
  render(<AuthProvider><SessionActions /></AuthProvider>)
  await act(async () => {})
  expect(screen.getByText('signed in')).toBeTruthy()
  vi.mocked(api.auth.session).mockResolvedValue({ authenticated: true, username: 'admin', role: 'viewer', expires_at: new Date(Date.now() + 600000).toISOString() })
  await act(async () => { await vi.advanceTimersByTimeAsync(60000) })
  expect(screen.getByLabelText('Role').textContent).toBe('viewer')
})

it('preserves login and refreshes permissions after a temporary validation failure', async () => {
  render(<AuthProvider><SessionActions /></AuthProvider>)
  await screen.findByText('signed in')
  expect(screen.getByLabelText('Role').textContent).toBe('admin')
  vi.mocked(api.auth.session).mockRejectedValueOnce(Object.assign(new ApiError('unavailable', 503), { status: 503 }))
  fireEvent.focus(window)
  await waitFor(() => expect(screen.getByLabelText('Role').textContent).toBe(''))
  expect(getSession()?.token).toBe('test-session')
  expect(screen.getByText('signed in')).toBeTruthy()
  fireEvent.focus(window)
  await waitFor(() => expect(screen.getByLabelText('Role').textContent).toBe('admin'))
})

it('ignores old identity responses after a different tab replaces the session', async () => {
  let finish!: (value: Awaited<ReturnType<typeof api.auth.session>>) => void
  vi.mocked(api.auth.session).mockReturnValueOnce(new Promise(resolve => { finish = resolve }))
  render(<AuthProvider><SessionActions /></AuthProvider>)
  vi.mocked(api.auth.session).mockResolvedValue({ authenticated: true, username: 'viewer', role: 'viewer', expires_at: new Date(Date.now() + 60000).toISOString() })
  setSession({ token: 'other-tab-session', expiry: Date.now() + 60000, remembered: false })
  fireEvent(window, new StorageEvent('storage', { key: 'ep_session' }))
  await waitFor(() => expect(screen.getByLabelText('Role').textContent).toBe('viewer'))
  await act(async () => { finish({ authenticated: true, username: 'admin', role: 'admin', expires_at: new Date(Date.now() + 60000).toISOString() }) })
  expect(getSession()?.token).toBe('other-tab-session')
  expect(screen.getByLabelText('Role').textContent).toBe('viewer')
  localStorage.removeItem('ep_session')
  fireEvent(window, new StorageEvent('storage', { key: 'ep_session' }))
  expect(screen.getByText('signed out')).toBeTruthy()
  expect(screen.getByLabelText('Role').textContent).toBe('')
})

it('keeps intentional logout on the login route while the protected page unmounts', async () => {
  render(<AuthProvider><RequireAuth><SessionActions /></RequireAuth></AuthProvider>)
  expect(await screen.findByText('signed in')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Log out' }))
  await waitFor(() => expect(navigation.replace).toHaveBeenCalled())
  expect(navigation.replace.mock.calls.every(([path]) => path === '/')).toBe(true)
  expect(getSession()).toBeNull()
})

it('does not restore a logged-out token from a delayed session validation', async () => {
  let finish!: (value: Awaited<ReturnType<typeof api.auth.session>>) => void
  vi.mocked(api.auth.session).mockReturnValue(new Promise(resolve => { finish = resolve }))
  render(<AuthProvider><SessionActions /></AuthProvider>)
  fireEvent.click(screen.getByRole('button', { name: 'Log out' }))
  await waitFor(() => expect(getSession()).toBeNull())
  await act(async () => { finish({ authenticated: true, expires_at: new Date(Date.now() + 60000).toISOString(), username: 'admin', role: 'admin' }) })
  expect(getSession()).toBeNull()
  expect(screen.getByText('signed out')).toBeTruthy()
})

it('uses the expired-session route consistently when validation rejects the session', async () => {
  vi.mocked(api.auth.session).mockResolvedValue({ authenticated: false } as never)
  render(<AuthProvider><RequireAuth><SessionActions /></RequireAuth></AuthProvider>)
  await waitFor(() => expect(navigation.replace).toHaveBeenCalled())
  expect(navigation.replace.mock.calls.every(([path]) => path === '/session-expired')).toBe(true)
})

it('ends a disabled account session when validation returns 403', async () => {
  vi.mocked(api.auth.session).mockRejectedValue(Object.assign(new ApiError('account disabled', 403), { status: 403 }))
  render(<AuthProvider><RequireAuth><SessionActions /></RequireAuth></AuthProvider>)
  await waitFor(() => expect(navigation.replace).toHaveBeenCalledWith('/session-expired'))
  expect(getSession()).toBeNull()
})

it('preserves the token without granting a role during a temporary account read failure', async () => {
  vi.mocked(api.auth.session).mockRejectedValue(Object.assign(new ApiError('account lookup unavailable', 503), { status: 503 }))
  render(<AuthProvider><SessionActions /></AuthProvider>)
  expect(await screen.findByText('signed in')).toBeTruthy()
  expect(getSession()?.token).toBe('test-session')
  expect(screen.getByLabelText('Role').textContent).toBe('')
  expect(navigation.replace).not.toHaveBeenCalled()
})

it('clears the local session while logout is pending and preserves a later login', async () => {
  let finish!: (value: { ok: true }) => void
  vi.mocked(api.auth.logout).mockReturnValue(new Promise(resolve => { finish = resolve }))
  render(<AuthProvider><SessionActions /></AuthProvider>)
  await screen.findByText('signed in')
  fireEvent.click(screen.getByRole('button', { name: 'Log out' }))
  expect(getSession()).toBeNull()
  expect(screen.getByText('signed out')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Log in' }))
  await waitFor(() => expect(getSession()?.token).toBe('new-session'))
  await act(async () => { finish({ ok: true }) })
  expect(getSession()?.token).toBe('new-session')
  expect(screen.getByText('signed in')).toBeTruthy()
})

it('clears the previous role during login and ignores identity responses after logout', async () => {
  render(<AuthProvider><SessionActions /></AuthProvider>)
  await screen.findByText('signed in')
  expect(screen.getByLabelText('Role').textContent).toBe('admin')
  let finish!: (value: Awaited<ReturnType<typeof api.auth.session>>) => void
  vi.mocked(api.auth.session).mockReturnValue(new Promise(resolve => { finish = resolve }))
  fireEvent.click(screen.getByRole('button', { name: 'Log in' }))
  await waitFor(() => expect(getSession()?.token).toBe('new-session'))
  expect(screen.getByLabelText('Role').textContent).toBe('')
  fireEvent.click(screen.getByRole('button', { name: 'Log out' }))
  await waitFor(() => expect(getSession()).toBeNull())
  await act(async () => { finish({ authenticated: true, role: 'admin', expires_at: new Date(Date.now()+60000).toISOString() }) })
  expect(screen.getByLabelText('Role').textContent).toBe('')
})
