import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { EntryKeysPanel } from './entry-keys-panel'
import { I18nProvider } from '@/lib/i18n'
import { api, ApiError } from '@/lib/api'
import { toast } from 'sonner'

vi.mock('@/lib/api', () => ({ ApiError: class extends Error {}, api: { entryKeys: { list: vi.fn(), create: vi.fn(), remove: vi.fn() } } }))
vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))
const view = (revision = 0) => <I18nProvider><EntryKeysPanel key={revision} /></I18nProvider>
beforeEach(() => {
  vi.resetAllMocks()
  localStorage.setItem('ep_locale', 'en')
  vi.mocked(api.entryKeys.list).mockResolvedValue({ keys: [{ name: 'client', key: 'old-secret' }] })
})
afterEach(() => { cleanup(); localStorage.clear() })

it('requires confirmation before replacing a named key and masks the replacement', async () => {
  vi.mocked(api.entryKeys.create).mockResolvedValue({ name: 'client', key: 'new-secret' })
  render(view())
  await screen.findByText('client')
  fireEvent.click(screen.getByRole('button', { name: 'Show key for client' }))
  expect(screen.getByText('old-secret')).toBeTruthy()
  fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'client' } })
  fireEvent.change(screen.getByLabelText('Key'), { target: { value: 'new-secret' } })
  fireEvent.click(screen.getByRole('button', { name: 'Add key' }))
  expect(api.entryKeys.create).not.toHaveBeenCalled()
  const dialog = screen.getByRole('alertdialog')
  expect(within(dialog).getByText(/“client” already exists/)).toBeTruthy()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Replace key' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(api.entryKeys.create).toHaveBeenCalledWith({ name: 'client', key: 'new-secret', replace: true })
  expect(screen.queryByText('new-secret')).toBeNull()
  expect(screen.getByRole('button', { name: 'Show key for client' })).toBeTruthy()
})

it('keeps deletion open on failure and blocks duplicate requests while retrying', async () => {
  let finish!: () => void
  vi.mocked(api.entryKeys.remove).mockRejectedValueOnce(new Error('disk unavailable')).mockReturnValueOnce(new Promise(resolve => { finish = () => resolve() }))
  render(view())
  await screen.findByText('client')
  fireEvent.click(screen.getByRole('button', { name: 'Delete key for client' }))
  const dialog = screen.getByRole('alertdialog')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Delete' }))
  await waitFor(() => expect(toast.error).toHaveBeenCalledWith('Failed to delete key', { description: 'disk unavailable' }))
  expect(screen.getByRole('alertdialog')).toBeTruthy()
  const confirm = within(dialog).getByRole('button', { name: 'Delete' }) as HTMLButtonElement
  fireEvent.click(confirm)
  expect(confirm.disabled).toBe(true)
  fireEvent.click(confirm)
  expect(api.entryKeys.remove).toHaveBeenCalledTimes(2)
  fireEvent.keyDown(dialog, { key: 'Escape' })
  expect(screen.getByRole('alertdialog')).toBeTruthy()
  await act(async () => { finish() })
  expect(screen.queryByRole('alertdialog')).toBeNull()
  expect(screen.getByText('No API keys configured')).toBeTruthy()
})

it('creates without replacing unseen keys and preserves input when creation fails', async () => {
  vi.mocked(api.entryKeys.create).mockRejectedValue(new Error('key name already exists'))
  render(view())
  await screen.findByText('client')
  fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'new-client' } })
  fireEvent.change(screen.getByLabelText('Key'), { target: { value: 'new-secret' } })
  fireEvent.click(screen.getByRole('button', { name: 'Add key' }))
  await waitFor(() => expect(toast.error).toHaveBeenCalled())
  expect(api.entryKeys.create).toHaveBeenCalledWith({ name: 'new-client', key: 'new-secret', replace: false })
  expect((screen.getByLabelText('Name') as HTMLInputElement).value).toBe('new-client')
  expect((screen.getByLabelText('Key') as HTMLInputElement).value).toBe('new-secret')
})

it('cancels the old read and loads imported keys when the configuration revision changes', async () => {
  let finish!: (value: { keys: { name: string; key: string }[] }) => void
  vi.mocked(api.entryKeys.list).mockReturnValueOnce(new Promise(resolve => { finish = resolve }))
  const page = render(view())
  const oldSignal = vi.mocked(api.entryKeys.list).mock.calls[0][0]!
  vi.mocked(api.entryKeys.list).mockResolvedValue({ keys: [{ name: 'imported', key: 'imported-secret' }] })
  page.rerender(view(1))
  expect(oldSignal.aborted).toBe(true)
  await screen.findByText('imported')
  await act(async () => { finish({ keys: [{ name: 'stale', key: 'stale-secret' }] }) })
  expect(screen.queryByText('stale')).toBeNull()
})

it('does not offer key mutations after an authorization failure', async () => {
  vi.mocked(api.entryKeys.list).mockRejectedValue(Object.assign(new ApiError('forbidden', 403), { status: 403 }))
  render(view())
  await screen.findByText('You do not have permission to manage API keys')
  expect(screen.queryByRole('button', { name: 'Add key' })).toBeNull()
})

it('provides a manual copy path when clipboard access fails', async () => {
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: vi.fn().mockRejectedValue(new Error('denied')) } })
  render(view())
  await screen.findByText('client')
  fireEvent.click(screen.getByRole('button', { name: 'Copy key for client' }))
  await waitFor(() => expect(toast.error).toHaveBeenCalledWith('Could not copy. Reveal the key and copy it manually.'))
})
