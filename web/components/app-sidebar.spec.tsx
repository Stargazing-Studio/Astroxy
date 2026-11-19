import { act, cleanup, render, screen, within } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { AppSidebar } from './app-sidebar'
import { I18nProvider } from '@/lib/i18n'

const user = vi.hoisted(() => ({ isAdmin: false }))
vi.mock('next/navigation', () => ({ usePathname: () => '/probes' }))
vi.mock('@/lib/auth-context', () => ({ useAuth: () => user }))
vi.mock('@/hooks/use-health', () => ({ useHealthStatus: () => 'online' }))
afterEach(() => { cleanup(); localStorage.clear(); user.isAdmin = false })

it('groups workflows, identifies the current page, and retains read-only access links', () => {
  localStorage.setItem('ep_locale', 'en')
  render(<I18nProvider><AppSidebar /></I18nProvider>)
  expect(screen.getByRole('link', { name: 'Regional probes' }).getAttribute('aria-current')).toBe('page')
  expect(screen.getByRole('region', { name: 'Proxies and checks' })).toBeTruthy()
  expect(screen.getByRole('link', { name: 'Subscriptions' })).toBeTruthy()
  expect(screen.getByRole('link', { name: 'Distribute' })).toBeTruthy()
  expect(screen.queryByRole('link', { name: 'Users' })).toBeNull()
})

it('labels the mobile navigation and keeps admin-only management there', async () => {
  localStorage.setItem('ep_locale', 'en')
  user.isAdmin = true
  render(<I18nProvider><AppSidebar /></I18nProvider>)
  await act(async () => { window.dispatchEvent(new Event('sidebar:toggle')) })
  const dialog = await screen.findByRole('dialog', { name: 'Main navigation' })
  expect(within(dialog).getByRole('link', { name: 'Users' })).toBeTruthy()
})
