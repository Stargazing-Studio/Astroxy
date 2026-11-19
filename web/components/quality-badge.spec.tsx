import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, it } from 'vitest'
import { QualityBadge } from './quality-badge'
import { I18nProvider } from '@/lib/i18n'
afterEach(cleanup)
it.each([['no_exit_ip', 'Exit IP unavailable'], ['database_unavailable', 'Database unavailable'], ['unknown', 'Insufficient data']])('explains missing quality for %s', (status, label) => {
  localStorage.setItem('ep_locale', 'en')
  render(<I18nProvider><QualityBadge score={0} type="unknown" status={status} /></I18nProvider>)
  expect(screen.getByText(label).getAttribute('title')).toBeTruthy()
  expect(screen.queryByText('Residential')).toBeNull()
})
