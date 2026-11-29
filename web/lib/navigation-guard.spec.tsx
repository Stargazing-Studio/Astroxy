import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { useState } from 'react'
import { NavigationGuard, requestNavigation, useUnsavedChanges } from './navigation-guard'

vi.mock('@/lib/i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
afterEach(() => { cleanup(); vi.restoreAllMocks() })

function Editor({ navigate }: { navigate: () => void }) {
  const [dirty, setDirty] = useState(false)
  useUnsavedChanges(dirty)
  return <>
    <input aria-label="draft" onChange={() => setDirty(true)} />
    <button onClick={() => requestNavigation(navigate)}>Navigate</button>
    <button onClick={() => setDirty(false)}>Saved</button>
    <a href="/nodes">Nodes</a>
  </>
}

it('keeps another editor protected when a clean editor unmounts', async () => {
  const navigate = vi.fn()
  function CleanEditor() { useUnsavedChanges(false); return null }
  function Workspace() {
    const [open, setOpen] = useState(true)
    return <><Editor navigate={navigate} />{open && <CleanEditor />}<button onClick={() => setOpen(false)}>Hide clean panel</button></>
  }
  render(<NavigationGuard><Workspace /></NavigationGuard>)
  fireEvent.change(screen.getByLabelText('draft'), { target: { value: 'keep' } })
  fireEvent.click(screen.getByText('Hide clean panel'))
  fireEvent.click(screen.getByRole('button', { name: 'Navigate' }))
  await screen.findByRole('alertdialog')
  expect(navigate).not.toHaveBeenCalled()
})

it('preserves edits on cancelled link navigation and allows navigation after saving', async () => {
  const navigate = vi.fn()
  history.replaceState({}, '', '/settings')
  render(<NavigationGuard><Editor navigate={navigate} /></NavigationGuard>)
  fireEvent.change(screen.getByLabelText('draft'), { target: { value: 'unsaved' } })
  fireEvent.click(screen.getByRole('link', { name: 'Nodes' }))
  expect(await screen.findByRole('alertdialog')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'settings.stay' }))
  expect((screen.getByLabelText('draft') as HTMLInputElement).value).toBe('unsaved')
  fireEvent.click(screen.getByRole('button', { name: 'Navigate' }))
  expect(navigate).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'settings.stay' }))
  fireEvent.click(screen.getByRole('button', { name: 'Saved' }))
  fireEvent.click(screen.getByRole('button', { name: 'Navigate' }))
  expect(navigate).toHaveBeenCalledOnce()
})

it('restores the current history entry before asking to discard on back', async () => {
  history.replaceState({}, '', '/dashboard')
  render(<NavigationGuard><Editor navigate={() => {}} /></NavigationGuard>)
  history.pushState({}, '', '/settings')
  fireEvent.change(screen.getByLabelText('draft'), { target: { value: 'keep' } })
  await act(async () => { history.back() })
  await screen.findByRole('alertdialog')
  expect(location.pathname).toBe('/settings')
  fireEvent.click(screen.getByRole('button', { name: 'settings.stay' }))
  expect((screen.getByLabelText('draft') as HTMLInputElement).value).toBe('keep')
  await act(async () => { history.back() })
  await screen.findByRole('alertdialog')
  fireEvent.click(screen.getByRole('button', { name: 'settings.leave' }))
  await waitFor(() => expect(location.pathname).toBe('/dashboard'))
})

it('protects document navigation but leaves new-tab links usable', () => {
  render(<NavigationGuard><Editor navigate={() => {}} /></NavigationGuard>)
  fireEvent.change(screen.getByLabelText('draft'), { target: { value: 'keep' } })
  const unload = new Event('beforeunload', { cancelable: true })
  window.dispatchEvent(unload)
  expect(unload.defaultPrevented).toBe(true)
  const link = screen.getByRole('link', { name: 'Nodes' })
  link.addEventListener('click', event => event.preventDefault(), { once: true })
  fireEvent.click(link, { ctrlKey: true })
  expect(screen.queryByRole('alertdialog')).toBeNull()
})
