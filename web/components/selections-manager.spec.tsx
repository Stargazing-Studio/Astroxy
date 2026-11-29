import { selectChoice } from '@/lib/test-controls'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { SelectionsManager } from './selections-manager'
import { I18nProvider } from '@/lib/i18n'
import { api, ApiError } from '@/lib/api'
import { SelectionRecord } from '@/lib/types'

const identity = vi.hoisted(() => ({ role: 'admin', username: 'alice' }))
vi.mock('@/lib/auth-context', () => ({ useAuth: () => identity }))
vi.mock('@/lib/api', () => ({ ApiError: class extends Error { constructor(message: string, public status: number) { super(message) } }, api: { selections: { list: vi.fn(), save: vi.fn(), preview: vi.fn(), remove: vi.fn() }, probes: { list: vi.fn() } } }))
beforeEach(() => { vi.resetAllMocks(); localStorage.setItem('ep_locale', 'en'); identity.role = 'admin'; vi.mocked(api.probes.list).mockResolvedValue([]); vi.mocked(api.selections.list).mockResolvedValue({ items: [], references: {} }) })
afterEach(() => { cleanup(); localStorage.clear() })

it('saves multi-country rules and preserves a conflicting edit', async () => {
  vi.mocked(api.selections.save).mockRejectedValue(new ApiError('changed', 409))
  vi.mocked(api.selections.preview).mockResolvedValue({ total: 5, excluded: 3, items: [] })
  render(<I18nProvider><SelectionsManager /></I18nProvider>)
  fireEvent.click(screen.getByRole('button', { name: 'New selection' }))
  fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'JP and US' } })
  await selectChoice(screen.getByLabelText('Purpose'), 'group' )
  const countries = screen.getByLabelText('Country codes (comma separated)')
  fireEvent.change(countries, { target: { value: 'JP, US' } }); fireEvent.blur(countries)
  fireEvent.click(screen.getByRole('button', { name: 'Preview matches' }))
  await screen.findByText('5 matching nodes; 3 excluded.')
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  expect((await screen.findByRole('alert')).textContent).toContain('Your draft is preserved')
  expect(api.selections.save).toHaveBeenCalledWith(expect.objectContaining({ name: 'JP and US', kind: 'group', spec: expect.objectContaining({ countries: ['JP', 'US'], statuses: ['healthy'] }) }))
  expect((screen.getByLabelText('Name') as HTMLInputElement).value).toBe('JP and US')
})

it('shows references and prevents deleting a listener group', async () => {
  const rec: SelectionRecord = { id: 'g', name: 'JP', kind: 'group', owner: 'admin', version: 4, spec: { version: 1 } }
  vi.mocked(api.selections.list).mockResolvedValue({ items: [rec], references: { g: ['Japan port'] } })
  render(<I18nProvider><SelectionsManager /></I18nProvider>)
  fireEvent.click(await screen.findByRole('button', { name: 'Edit' }))
  expect(screen.getByText(/Japan port/)).toBeTruthy()
  expect((screen.getByRole('button', { name: 'Delete' }) as HTMLButtonElement).disabled).toBe(true)
})

it('lets viewers create personal selections without offering business groups', () => {
  identity.role = 'viewer'
  render(<I18nProvider><SelectionsManager /></I18nProvider>)
  fireEvent.click(screen.getByRole('button', { name: 'New selection' }))
  expect(screen.queryByRole('option', { name: 'Business smart group' })).toBeNull()
})
