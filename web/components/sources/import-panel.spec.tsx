import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { ImportPanel } from './import-panel'
import { I18nProvider } from '@/lib/i18n'
import { api, ApiError } from '@/lib/api'

const push = vi.hoisted(() => vi.fn())
vi.mock('next/navigation', () => ({ useRouter: () => ({ push }) }))
vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))
vi.mock('@/lib/api', () => ({
  ApiError: class extends Error { constructor(message: string, public status: number) { super(message) } },
  api: { importer: { parse: vi.fn(), import: vi.fn() }, check: { start: vi.fn() }, nodes: { export: vi.fn() } },
}))

beforeEach(() => {
  vi.resetAllMocks()
  localStorage.setItem('ep_locale', 'en')
  vi.mocked(api.importer.parse).mockResolvedValue({ detectedFormat: 'raw', valid: 2, invalid: 0, duplicate: 1, errors: [] })
  vi.mocked(api.importer.import).mockResolvedValue({ imported: 2, valid: 2, invalid: 0, duplicate: 1, nodeIDs: ['a', 'b'], batchID: 'only-these' })
})
afterEach(() => { cleanup(); localStorage.clear() })

const importNodes = async () => {
  render(<I18nProvider><ImportPanel /></I18nProvider>)
  fireEvent.change(screen.getByRole('textbox', { name: 'Import nodes' }), { target: { value: 'http://a.test:80\nhttp://b.test:80' } })
  fireEvent.click(screen.getByRole('button', { name: 'Parse' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Import 2 nodes' }))
  return await screen.findByRole('button', { name: 'Check this import' })
}

it('views and starts only the imported selection and announces its job', async () => {
  vi.mocked(api.check.start).mockResolvedValue({ job_id: 'selected-job' })
  const started = vi.fn()
  window.addEventListener('check:started', started)
  try {
    const check = await importNodes()
    fireEvent.click(screen.getByRole('button', { name: 'View this import' }))
    expect(push).toHaveBeenCalledWith('/nodes?batch=only-these')
    fireEvent.click(check)
    await waitFor(() => expect(started).toHaveBeenCalled())
    expect(api.check.start).toHaveBeenCalledWith('only-these')
    expect((started.mock.calls[0][0] as CustomEvent).detail).toBe('selected-job')
    expect((check as HTMLButtonElement).disabled).toBe(true)
    expect((screen.getByRole('button', { name: 'Import 2 nodes' }) as HTMLButtonElement).disabled).toBe(true)
  } finally { window.removeEventListener('check:started', started) }
})

it('keeps a failed start recoverable and locks input only during submission', async () => {
  let reject!: (error: Error) => void
  vi.mocked(api.check.start).mockReturnValue(new Promise((_, fail) => { reject = fail }))
  const check = await importNodes()
  fireEvent.click(check)
  expect((screen.getByRole('textbox') as HTMLTextAreaElement).disabled).toBe(true)
  await act(async () => { reject(new ApiError('different scope', 409)) })
  expect((await screen.findByRole('alert')).textContent).toContain('different selection')
  expect((check as HTMLButtonElement).disabled).toBe(false)
  expect((screen.getByRole('textbox') as HTMLTextAreaElement).value).toContain('a.test')
  expect(screen.getByRole('button', { name: 'View this import' })).toBeTruthy()
})

it('does not offer a successful batch after import persistence fails', async () => {
  vi.mocked(api.importer.import).mockRejectedValue(new Error('storage unavailable'))
  render(<I18nProvider><ImportPanel /></I18nProvider>)
  fireEvent.change(screen.getByRole('textbox'), { target: { value: 'http://a.test:80' } })
  fireEvent.click(screen.getByRole('button', { name: 'Parse' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Import 2 nodes' }))
  await screen.findByText('storage unavailable')
  expect(screen.queryByRole('button', { name: 'Check this import' })).toBeNull()
  expect(screen.queryByText(/Saved .* nodes/)).toBeNull()
  expect((screen.getByRole('textbox') as HTMLTextAreaElement).value).toBe('http://a.test:80')
})
