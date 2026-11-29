import { useState } from 'react'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it } from 'vitest'
import { ProbeTargetsEditor } from './probe-targets-editor'
import { I18nProvider } from '@/lib/i18n'
import type { ProbeTarget } from '@/lib/types'

afterEach(() => { cleanup(); localStorage.clear() })

function Editor() {
  const [targets, setTargets] = useState<ProbeTarget[]>([])
  return <I18nProvider><ProbeTargetsEditor value={targets} onChange={setTargets} /><output data-testid="targets">{JSON.stringify(targets)}</output></I18nProvider>
}

it('edits response conditions without losing their URL and supports removal', () => {
  localStorage.setItem('ep_locale', 'en')
  render(<Editor />)
  fireEvent.click(screen.getByRole('button', { name: 'Add probe target' }))
  fireEvent.change(screen.getByLabelText('Probe URL'), { target: { value: 'https://check.example/content' } })
  fireEvent.change(screen.getByLabelText('Expected status'), { target: { value: '200' } })
  fireEvent.change(screen.getByLabelText('Required response text (optional)'), { target: { value: 'expected payload' } })
  expect(JSON.parse(screen.getByTestId('targets').textContent!)).toEqual([{ url: 'https://check.example/content', status: 200, bodyContains: 'expected payload' }])
  fireEvent.click(screen.getByRole('button', { name: 'Remove target 1' }))
  expect(screen.getByTestId('targets').textContent).toBe('[]')
})
