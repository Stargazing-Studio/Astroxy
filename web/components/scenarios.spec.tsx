import { useState } from 'react'
import { afterEach, expect, it } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { ScenarioEditor, scenarioDraftValid } from './scenario-editor'
import { ScenarioResults } from './scenario-results'
import { I18nProvider } from '@/lib/i18n'
import type { ScenarioTemplate } from '@/lib/types'

const plan: ScenarioTemplate = { name: 'Business', url: 'https://app.example/check', kind: 'http', successStatus: 200, successText: 'ready', regionBlockedText: '', timeoutSeconds: 5, ttlSeconds: 900 }
afterEach(() => { cleanup(); localStorage.clear() })

it('preserves cleared numeric drafts and rejects invalid templates', () => {
  localStorage.setItem('ep_locale', 'en')
  function Editor() { const [value, setValue] = useState([plan]); return <I18nProvider><ScenarioEditor value={value} onChange={setValue} /><output>{String(scenarioDraftValid(value))}</output></I18nProvider> }
  render(<Editor />)
  const timeout = screen.getByLabelText('Scenario timeout (seconds)' ) as HTMLInputElement
  fireEvent.change(timeout, { target: { value: '' } })
  expect(timeout.value).toBe('')
  expect(screen.getByRole('status').textContent).toBe('false')
  fireEvent.change(timeout, { target: { value: '5' } })
  expect(screen.getByRole('status').textContent).toBe('true')
  for (const patch of [{ timeoutSeconds: 16 }, { ttlSeconds: 59 }, { successStatus: 403 }, { url: 'file:///tmp/test' }, { kind: 'request_echo' as const, url: 'http://echo.example' }]) expect(scenarioDraftValid([{ ...plan, ...patch }])).toBeFalsy()
  expect(scenarioDraftValid([plan, plan])).toBeFalsy()
})

it('shows expired evidence without preserving a trusted anonymity label', () => {
  localStorage.setItem('ep_locale', 'en')
  render(<I18nProvider><ScenarioResults value={[{ template: plan, state: 'success', statusCode: 200, durationMs: 30, checkedAt: '2020-01-01T00:00:00Z', expiresAt: '2020-01-01T00:15:00Z', anonymity: 'elite' }]} /></I18nProvider>)
  expect(screen.queryByText(/elite/)).toBeNull()
  expect(screen.getByText('Result expired')).toBeTruthy()
})
