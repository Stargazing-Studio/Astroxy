import { selectChoice } from '@/lib/test-controls'
import { useState } from 'react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { AlertsEditor, alertDraftValid } from './alerts-editor'
import { api } from '@/lib/api'
import { I18nProvider } from '@/lib/i18n'
import type { AlertSettings } from '@/lib/types'

vi.mock('@/lib/api', () => ({ api: { alerts: { status: vi.fn() }, sources: { list: vi.fn() }, probes: { list: vi.fn() } } }))
beforeEach(() => { vi.resetAllMocks(); localStorage.setItem('ep_locale', 'en'); vi.mocked(api.sources.list).mockResolvedValue([{ id: 's1', name: 'Primary source' }] as never); vi.mocked(api.probes.list).mockResolvedValue([]) })
afterEach(() => { cleanup(); localStorage.clear() })

function Editor() {
  const [value, setValue] = useState<AlertSettings>({ enabled: false, url: '', rules: [] })
  return <I18nProvider><AlertsEditor value={value} onChange={setValue} /><output>{JSON.stringify(value)}</output><span data-testid="valid">{String(alertDraftValid(value))}</span></I18nProvider>
}

it('lets operators select an actual source and preserves incomplete numeric drafts', async () => {
  render(<Editor />)
  fireEvent.click(screen.getByRole('button', { name: 'Add rule' }))
  fireEvent.change(screen.getByLabelText('Rule name'), { target: { value: 'Source incident' } })
  await selectChoice(screen.getByLabelText('Condition'), 'source_failures' )

  await selectChoice(screen.getByLabelText('Source or probe ID'), 's1' )
  expect(screen.getByRole('status').textContent).toContain('"objectId":"s1"')
  fireEvent.change(screen.getByLabelText('Consecutive failures at least'), { target: { value: '' } })
  expect(screen.getByTestId('valid').textContent).toBe('false')
})

it('keeps delivery errors visible and permits an explicit retry', async () => {
  vi.mocked(api.alerts.status).mockRejectedValueOnce(new Error('database offline')).mockResolvedValue({ items: [] })
  render(<Editor />)
  fireEvent.click(screen.getByRole('button', { name: 'Read delivery status' }))
  expect(await screen.findByRole('alert')).toHaveProperty('textContent', 'database offline')
  fireEvent.click(screen.getByRole('button', { name: 'Read delivery status' }))
  await screen.findByText('No deliveries yet')
  await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
})
