import type { ReactNode } from 'react'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { I18nProvider } from '@/lib/i18n'
import { api } from '@/lib/api'
import ClientsPage from './page'

const auth = vi.hoisted(() => ({ isAdmin: true }))
vi.mock('@/lib/auth-context', () => ({ useAuth: () => auth }))
vi.mock('@/components/app-shell', () => ({ AppShell: ({ children }: { children: ReactNode }) => <main>{children}</main> }))
vi.mock('@/components/client-manager', () => ({ ClientManager: ({ profiles }: { profiles: { name: string }[] }) => <div>Manage {profiles.map(p => p.name).join(', ')}</div> }))
vi.mock('@/components/business-controls', () => ({ BusinessControls: () => <div>Business controls</div> }))
vi.mock('@/lib/api', () => ({ api: { config: { get: vi.fn() } } }))

beforeEach(() => { vi.resetAllMocks(); auth.isAdmin = true; localStorage.setItem('ep_locale', 'en') })
afterEach(() => { cleanup(); localStorage.clear() })

it('does not request client configuration for a non-admin', () => {
  auth.isAdmin = false
  render(<I18nProvider><ClientsPage /></I18nProvider>)
  expect(screen.getByRole('alert').textContent).toContain('Only administrators')
  expect(api.config.get).not.toHaveBeenCalled()
})

it('retries failed configuration and supplies the actual listener profiles', async () => {
  vi.mocked(api.config.get).mockRejectedValueOnce(new Error('Offline')).mockResolvedValue({ listenerProfiles: [{ id: 'jp', name: 'Tokyo' }] } as never)
  render(<I18nProvider><ClientsPage /></I18nProvider>)
  await screen.findByRole('alert')
  expect(screen.queryByText('Manage Tokyo')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
  await screen.findByText('Manage Tokyo')
  const tab = screen.getByRole('tab', { name: 'Sessions and target feedback' })
  fireEvent.mouseDown(tab, { button: 0 }); fireEvent.click(tab)
  await screen.findByText('Business controls')
  await waitFor(() => expect(api.config.get).toHaveBeenCalledTimes(2))
})
