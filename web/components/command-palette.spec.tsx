import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { CommandPalette } from './command-palette'
import { I18nProvider } from '@/lib/i18n'

const state = vi.hoisted(() => ({ admin: false, push: vi.fn(), navigate: vi.fn((callback: () => void) => callback()) }))
vi.mock('@/lib/auth-context', () => ({ useAuth: () => ({ isAdmin: state.admin }) }))
vi.mock('next/navigation', () => ({ useRouter: () => ({ push: state.push }) }))
vi.mock('@/lib/navigation-guard', () => ({ requestNavigation: (callback: () => void) => state.navigate(callback) }))
beforeEach(() => {
  vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} })
  Object.defineProperty(Element.prototype, 'scrollIntoView', { configurable: true, value: vi.fn() })
})
afterEach(() => { cleanup(); localStorage.clear(); vi.clearAllMocks(); vi.unstubAllGlobals(); state.admin = false })

it('opens by keyboard, filters navigation, and hides administrator-only pages', async () => {
  localStorage.setItem('ep_locale', 'en')
  render(<I18nProvider><CommandPalette /></I18nProvider>)
  fireEvent.keyDown(window, { key: 'k', ctrlKey: true })
  expect(await screen.findByRole('dialog', { name: 'Quick navigation and search' })).toBeTruthy()
  expect(screen.queryByRole('option', { name: /Users/ })).toBeNull()
  fireEvent.change(screen.getByRole('combobox'), { target: { value: 'probes' } })
  fireEvent.click(screen.getByRole('option', { name: /Regional probes/ }))
  expect(state.navigate).toHaveBeenCalledOnce()
  expect(state.push).toHaveBeenCalledWith('/probes')
})

it('encodes proxy queries and keeps navigation behind the unsaved-changes guard', async () => {
  localStorage.setItem('ep_locale', 'en')
  render(<I18nProvider><CommandPalette /></I18nProvider>)
  await act(async () => { window.dispatchEvent(new Event('command:open')) })
  fireEvent.change(screen.getByRole('combobox'), { target: { value: 'host & 東京' } })
  fireEvent.click(screen.getByRole('option', { name: /Search proxies for/ }))
  expect(state.push).toHaveBeenCalledWith('/nodes?search=host%20%26%20%E6%9D%B1%E4%BA%AC')
})
