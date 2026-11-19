import { render, screen, cleanup } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { CheckJobProvider } from '@/lib/check-job-context'
import { CheckProgress } from './check-progress'
import { I18nProvider } from '@/lib/i18n'

const state = vi.hoisted(() => ({ job: { running: true, progress: { done: 3, total: 10, healthy: 2, unhealthy: 1, skipped: 0, persisted: 3 }, error: null } }))
vi.mock('@/hooks/use-check-job', () => ({ useCheckJob: () => state.job }))
afterEach(cleanup)
it('shows actual counts and a progress link on protected pages', () => {
  localStorage.setItem('ep_locale', 'en')
  render(<I18nProvider><CheckJobProvider><CheckProgress /></CheckJobProvider></I18nProvider>)
  expect(screen.getByRole('status').textContent).toContain('3/10')
  expect(screen.getByRole('link', { name: 'View check progress' }).getAttribute('href')).toBe('/diagnostics')
  expect(screen.getByText('Healthy 2 · Unavailable 1 · Remaining 7')).toBeTruthy()
})


it('separates discarded results from unavailable proxies', () => {
  localStorage.setItem('ep_locale', 'en')
  state.job.progress = { done: 5, total: 5, healthy: 1, unhealthy: 1, skipped: 3, persisted: 2 }
  render(<I18nProvider><CheckJobProvider><CheckProgress /></CheckJobProvider></I18nProvider>)
  expect(screen.getByText('Healthy 1 · Unavailable 1 · Remaining 0')).toBeTruthy()
  expect(screen.getByText('Saved 2 results; skipped 3 deleted, changed or superseded nodes.')).toBeTruthy()
})
