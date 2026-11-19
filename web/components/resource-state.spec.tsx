import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { ResourceState } from './resource-state'
import { I18nProvider } from '@/lib/i18n'

afterEach(() => { cleanup(); localStorage.clear() })

it('keeps old content with its timestamp and a retry after a refresh failure', () => {
  localStorage.setItem('ep_locale', 'en')
  const refresh = vi.fn().mockResolvedValue(true)
  render(<I18nProvider><ResourceState label="Sources" state={{ data: [], loading: false, error: 'offline', updatedAt: new Date('2026-11-17T12:00:00Z'), pollPaused: false, refresh }}><p>Previous sources</p></ResourceState></I18nProvider>)
  expect(screen.getByRole('alert').textContent).toContain('Showing data from')
  expect(screen.getByText('Previous sources')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
  expect(refresh).toHaveBeenCalledTimes(1)
})

it('does not display an empty-data chart when the initial read failed', () => {
  localStorage.setItem('ep_locale', 'en')
  render(<I18nProvider><ResourceState label="Sources" state={{ data: null, loading: false, error: 'offline', updatedAt: null, pollPaused: false, refresh: vi.fn() }}><p>0 sources</p></ResourceState></I18nProvider>)
  expect(screen.getByRole('alert')).toBeTruthy()
  expect(screen.queryByText('0 sources')).toBeNull()
})
