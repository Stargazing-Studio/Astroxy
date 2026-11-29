import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import type { ReactNode } from 'react'
import UsersPage from '@/app/(protected)/users/page'
import { I18nProvider } from '@/lib/i18n'
import { api } from '@/lib/api'
import { toast } from 'sonner'

const identity = vi.hoisted(() => ({ username: 'admin', role: 'admin', isAdmin: true, logout: vi.fn(), replace: vi.fn() }))
vi.mock('next/navigation', () => ({ useRouter: () => identity }))
vi.mock('@/lib/auth-context', () => ({ useAuth: () => identity }))
vi.mock('@/components/app-shell', () => ({ AppShell: ({ children }: { children: ReactNode }) => <main>{children}</main> }))
vi.mock('@/lib/api', () => ({ ApiError: class extends Error {}, api: { users: { list: vi.fn(), enable2FA: vi.fn(), disable2FA: vi.fn(), changePassword: vi.fn(), remove: vi.fn() } } }))
vi.mock('qrcode', () => ({ default: { toDataURL: vi.fn().mockResolvedValue('data:image/png;base64,test') } }))
vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))

beforeEach(() => {
  vi.clearAllMocks()
  localStorage.setItem('ep_locale', 'en')
  identity.username = 'admin'; identity.role = 'admin'; identity.isAdmin = true
  vi.mocked(api.users.list).mockResolvedValue({ items: [{ id: 'user', username: 'sample', role: 'viewer', disabled: false, totpEnabled: false, createdAt: '2026-11-09T00:00:00Z' }], total: 1 })
})
afterEach(() => { cleanup(); localStorage.clear() })
const page = () => render(<I18nProvider><UsersPage /></I18nProvider>)

it('does not fetch admin-only accounts before permission is known or for viewers', async () => {
  identity.username = ''; identity.role = ''; identity.isAdmin = false
  const view = page()
  await act(async () => {})
  expect(api.users.list).not.toHaveBeenCalled()
  identity.username = 'viewer'; identity.role = 'viewer'
  view.rerender(<I18nProvider><UsersPage /></I18nProvider>)
  await waitFor(() => expect(identity.replace).toHaveBeenCalledWith('/dashboard'))
  expect(api.users.list).not.toHaveBeenCalled()
})

it('shows a failed account read with retry instead of an empty account list', async () => {
  vi.mocked(api.users.list).mockRejectedValueOnce(new Error('database unavailable'))
  page()
  expect(await screen.findByRole('alert')).toHaveProperty('textContent', expect.stringContaining('database unavailable'))
  expect(screen.queryByText('No users yet')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('sample')).toBeTruthy()
})

it('retries failed enrollment setup and keeps confirmation disabled without a secret', async () => {
  vi.mocked(api.users.enable2FA).mockRejectedValueOnce(new Error('temporarily unavailable')).mockResolvedValueOnce({ secret: 'test-secret', otpauth_uri: 'otpauth://totp/test' })
  page()
  fireEvent.click(await screen.findByRole('button', { name: 'Enable 2FA' }))
  const dialog = await screen.findByRole('dialog')
  expect(await within(dialog).findByRole('alert')).toHaveProperty('textContent', expect.stringContaining('temporarily unavailable'))
  expect(within(dialog).queryByPlaceholderText('000000')).toBeNull()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Retry' }))
  expect(await within(dialog).findByText('test-secret')).toBeTruthy()
})

it('keeps a failed deletion open with a retry action', async () => {
  vi.mocked(api.users.remove).mockRejectedValueOnce(new Error('write failed'))
  page()
  fireEvent.click(await screen.findByRole('button', { name: 'Delete' }))
  const dialog = await screen.findByRole('alertdialog')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Delete' }))
  await waitFor(() => expect(api.users.remove).toHaveBeenCalled())
  await act(async () => {})
  expect(screen.queryByRole('alertdialog')).toBeTruthy()
})

it('keeps backup codes visible on Escape and offers manual saving when copying fails', async () => {
  vi.mocked(api.users.enable2FA).mockResolvedValueOnce({ secret: 'test-secret', otpauth_uri: 'otpauth://totp/test' }).mockResolvedValueOnce({ ok: true, backup_codes: ['first-code', 'second-code'] })
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: vi.fn().mockRejectedValue(new Error('denied')) } })
  page()
  fireEvent.click(await screen.findByRole('button', { name: 'Enable 2FA' }))
  const input = await screen.findByLabelText('6-digit code')
  fireEvent.change(input, { target: { value: '123456' } })
  fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
  expect(await screen.findByText('first-code')).toBeTruthy()
  fireEvent.keyDown(document, { key: 'Escape' })
  expect(screen.getByText('first-code')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Copy codes' }))
  await waitFor(() => expect(toast.error).toHaveBeenCalledWith('Could not copy the codes. Select and save them manually.'))
  fireEvent.click(screen.getByRole('button', { name: 'I have saved the codes' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
})

it.each(['reset', 'disable-2fa'])('clears the current session after its own %s succeeds', async (action) => {
  vi.mocked(api.users.list).mockResolvedValue({ items: [{ id: 'self', username: 'admin', role: 'admin', disabled: false, totpEnabled: true, createdAt: '2026-11-09T00:00:00Z' }], total: 1 })
  vi.mocked(api.users.changePassword).mockResolvedValue({ ok: true })
  vi.mocked(api.users.disable2FA).mockResolvedValue({ ok: true })
  page()
  if (action === 'reset') {
    fireEvent.click(await screen.findByRole('button', { name: 'Change Password' }))
    fireEvent.change(screen.getByPlaceholderText('At least 8 characters'), { target: { value: 'updated-value' } })
    fireEvent.click(screen.getByRole('button', { name: 'Change' }))
    await waitFor(() => expect(api.users.changePassword).toHaveBeenCalledWith('self', 'updated-value'))
  } else {
    fireEvent.click(await screen.findByRole('button', { name: 'Disable 2FA' }))
    fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Disable' }))
    await waitFor(() => expect(api.users.disable2FA).toHaveBeenCalledWith('self'))
  }
  await waitFor(() => expect(identity.logout).toHaveBeenCalledOnce())
})
