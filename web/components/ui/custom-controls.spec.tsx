import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { useState } from 'react'
import { I18nProvider } from '@/lib/i18n'
import { selectChoice } from '@/lib/test-controls'
import { ChoiceSelect, ChoiceOption } from './choice-select'
import { DateField } from './date-field'
import { ValidatedForm } from './validated-form'
import { Input } from './input'
import { Button } from './button'
import { Checkbox } from './checkbox'

beforeEach(() => localStorage.setItem('ep_locale', 'en'))
afterEach(() => { cleanup(); localStorage.clear() })

it('selects and clears a custom choice without submitting and respects disabled fields', async () => {
  const submit = vi.fn()
  function View() {
    const [value, setValue] = useState('')
    return <I18nProvider><ValidatedForm onSubmit={event => { event.preventDefault(); submit() }}>
      <label>Network<ChoiceSelect value={value} onValueChange={setValue}><ChoiceOption value="">All networks</ChoiceOption><ChoiceOption value="jp">Tokyo</ChoiceOption><ChoiceOption disabled value="cn">Offline</ChoiceOption></ChoiceSelect></label>
      <fieldset disabled><label>Locked<ChoiceSelect value="" onValueChange={setValue}><ChoiceOption value="">Unavailable</ChoiceOption></ChoiceSelect></label><label><Checkbox />Locked option</label></fieldset>
      <output>{value}</output><Button>Cancel</Button>
    </ValidatedForm></I18nProvider>
  }
  render(<View />)
  await selectChoice(screen.getByLabelText('Network'), 'jp')
  expect(screen.getByRole('status').textContent).toBe('jp')
  await selectChoice(screen.getByLabelText('Network'), '')
  expect(screen.getByRole('status').textContent).toBe('')
  expect(screen.getByLabelText('Locked').matches(':disabled')).toBe(true)
  expect(screen.getByLabelText('Locked option').matches(':disabled')).toBe(true)
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(submit).not.toHaveBeenCalled()
})

it('shows inline validation, opens a collapsed invalid field and preserves the draft', () => {
  const submit = vi.fn()
  render(<I18nProvider><ValidatedForm onSubmit={event => { event.preventDefault(); submit() }}>
    <details><summary>Limits</summary><label>Count<Input required type="number" min={1} max={8} defaultValue="12" /></label></details>
    <Button type="submit">Save</Button>
  </ValidatedForm></I18nProvider>)
  fireEvent.click(screen.getByText('Save'))
  expect(screen.getByRole('alert').textContent).toContain('Must be at most 8')
  expect(document.activeElement).toBe(screen.getByLabelText('Count'))
  expect(document.querySelector('details')?.open).toBe(true)
  expect(submit).not.toHaveBeenCalled()
  fireEvent.input(screen.getByLabelText('Count'), { target: { value: '4' } })
  expect(screen.queryByRole('alert')).toBeNull()
  fireEvent.click(screen.getByText('Save'))
  expect(submit).toHaveBeenCalledOnce()
})

it('steps numeric inputs without submitting and preserves min/max limits', () => {
  const submit = vi.fn()
  function View() {
    const [value, setValue] = useState('2')
    return <I18nProvider><ValidatedForm onSubmit={submit}><label>Retries<Input type="number" min={1} max={3} value={value} onChange={event => setValue(event.target.value)} /></label><output>{value}</output></ValidatedForm></I18nProvider>
  }
  render(<View />)
  fireEvent.click(screen.getByLabelText('Increase value'))
  expect(screen.getByRole('status').textContent).toBe('3')
  fireEvent.click(screen.getByLabelText('Increase value'))
  expect(screen.getByRole('status').textContent).toBe('3')
  fireEvent.click(screen.getByLabelText('Decrease value'))
  expect(screen.getByRole('status').textContent).toBe('2')
  expect(submit).not.toHaveBeenCalled()
})

it('rejects impossible dates, uses a styled calendar and keeps wall-clock time unchanged', async () => {
  const submit = vi.fn()
  function View() {
    const [value, setValue] = useState('2026-11-21T14:35')
    return <I18nProvider><ValidatedForm onSubmit={event => { event.preventDefault(); submit(value) }}>
      <label>Expiry UTC<DateField withTime value={value} onValueChange={setValue} /></label>
      <Button type="submit">Save</Button>
    </ValidatedForm></I18nProvider>
  }
  render(<View />)
  fireEvent.change(screen.getByLabelText('Expiry UTC'), { target: { value: '2026-02-30 14:35' } })
  fireEvent.click(screen.getByText('Save'))
  expect(submit).not.toHaveBeenCalled()
  expect(screen.getByRole('alert')).toBeTruthy()
  fireEvent.change(screen.getByLabelText('Expiry UTC'), { target: { value: '2026-11-22 14:35' } })
  fireEvent.click(screen.getByText('Save'))
  expect(submit).toHaveBeenLastCalledWith('2026-11-22T14:35')
  fireEvent.click(screen.getByLabelText('Choose date'))
  expect(await screen.findByRole('grid')).toBeTruthy()
  await selectChoice(screen.getByLabelText('Hour'), '16')
  expect((screen.getByLabelText('Expiry UTC') as HTMLInputElement).value).toBe('2026-11-22 16:35')
  fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Clear' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect((screen.getByLabelText('Expiry UTC') as HTMLInputElement).value).toBe('')
})
