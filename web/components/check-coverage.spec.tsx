import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { CheckCoverage } from './check-coverage'
import { ProbeObservationDetails } from './probe-observation'
import { I18nProvider } from '@/lib/i18n'
import { api } from '@/lib/api'

vi.mock('@/lib/api', () => ({ api: { diagnostics: { checkCoverage: vi.fn() } } }))
const empty = { total: 0, healthy: 0, failed: 0, pending: 0, expired: 0, unsupported: 0, blocked: 0, disabled: 0, blacklisted: 0 }
beforeEach(() => { vi.resetAllMocks(); localStorage.setItem('ep_locale', 'en') })
afterEach(() => { cleanup(); localStorage.clear() })

it('does not turn a failed read into zeroes and allows retrying an empty pool', async () => {
  vi.mocked(api.diagnostics.checkCoverage).mockRejectedValueOnce(new Error('Service unavailable')).mockResolvedValue(empty)
  render(<I18nProvider><CheckCoverage /></I18nProvider>)
  expect((await screen.findByRole('alert')).textContent).toContain('Service unavailable')
  expect(screen.queryAllByRole('definition')).toHaveLength(0)
  fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
  await screen.findByText('0 nodes in the pool')
  expect(screen.getAllByRole('definition')).toHaveLength(8)
  expect(screen.queryByRole('alert')).toBeNull()
})

it('keeps the last snapshot visible if a refresh fails', async () => {
  vi.mocked(api.diagnostics.checkCoverage).mockResolvedValueOnce({ ...empty, total: 105, failed: 4, unsupported: 100, healthy: 1 }).mockRejectedValue(new Error('Read failed'))
  render(<I18nProvider><CheckCoverage /></I18nProvider>)
  await screen.findByText('105 nodes in the pool')
  expect(screen.getByText('Unsupported locally').nextElementSibling?.textContent).toBe('100')
  fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
  await screen.findByRole('alert')
  expect(screen.getByText('105 nodes in the pool')).toBeTruthy()
  await waitFor(() => expect(api.diagnostics.checkCoverage).toHaveBeenCalledTimes(2))
})

it('explains blocked attempts without showing a failed health conclusion', () => {
  render(<I18nProvider><ProbeObservationDetails observation={{ checkedAt: new Date().toISOString(), durationMs: 1, skipped: 'policy_blocked', steps: [{ stage: 'tcp', state: 'skipped', durationMs: 1 }] }} /></I18nProvider>)
  expect(screen.getByText(/Availability was not measured/)).toBeTruthy()
  expect(screen.getByText('Skipped')).toBeTruthy()
})
