import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { SourceCatalog } from './source-catalog'
import { I18nProvider } from '@/lib/i18n'
import { api } from '@/lib/api'
import type { Source } from '@/lib/types'

vi.mock('@/lib/api', () => ({ api: { sources: { catalog: vi.fn(), create: vi.fn() } } }))
const catalog = [
  { name: 'existing', url: 'https://feed.example/existing', homepage: 'https://feed.example', scheme: 'http', large: false },
  { name: 'country-list', url: 'https://feed.example/country', homepage: 'https://feed.example', scheme: 'socks5', extractRegex: '(?m)^([0-9.]+:[0-9]+):', large: false },
  { name: 'aggregate', url: 'https://feed.example/all', homepage: 'https://feed.example', scheme: 'http', large: true },
]
beforeEach(() => { vi.resetAllMocks(); localStorage.setItem('ep_locale', 'en'); vi.mocked(api.sources.catalog).mockResolvedValue(catalog) })
afterEach(() => { cleanup(); localStorage.clear() })

it('loads on opening, excludes existing URLs and retries only failed additions', async () => {
  const added = vi.fn()
  vi.mocked(api.sources.create).mockResolvedValueOnce({} as Source).mockRejectedValueOnce(new Error('retry source')).mockResolvedValue({} as Source)
  const { container } = render(<I18nProvider><SourceCatalog sources={[{url:catalog[0].url} as Source]} onAdded={added} /></I18nProvider>)
  expect(api.sources.catalog).not.toHaveBeenCalled()
  const details = container.querySelector('details')!
  details.open = true; fireEvent(details, new Event('toggle'))
  expect((await screen.findByRole('checkbox', { name: /existing/ })).hasAttribute('disabled')).toBe(true)
  fireEvent.click(screen.getByRole('checkbox', { name: /country-list/ }))
  fireEvent.click(screen.getByRole('checkbox', { name: /aggregate/ }))
  fireEvent.click(screen.getByRole('button', { name: 'Add selected (2)' }))
  await screen.findByText('retry source')
  expect(api.sources.create).toHaveBeenCalledWith(expect.objectContaining({scheme:'socks5',extractRegex:catalog[1].extractRegex,refreshInterval:'1h',enabled:true}))
  fireEvent.click(screen.getByRole('button', { name: 'Add selected (1)' }))
  await waitFor(() => expect(added).toHaveBeenCalledTimes(2))
  expect(api.sources.create).toHaveBeenCalledTimes(3)
})

it('does not lose an in-flight addition when the catalog is collapsed', async () => {
  let resolve!: (source: Source) => void
  vi.mocked(api.sources.create).mockReturnValue(new Promise(done => { resolve = done }))
  const { container } = render(<I18nProvider><SourceCatalog sources={[]} onAdded={() => {}} /></I18nProvider>)
  const details = container.querySelector('details')!
  details.open = true; fireEvent(details, new Event('toggle'))
  fireEvent.click(await screen.findByRole('checkbox', { name: /country-list/ }))
  fireEvent.click(screen.getByRole('button', { name: 'Add selected (1)' }))
  details.open = false; fireEvent(details, new Event('toggle'))
  details.open = true; fireEvent(details, new Event('toggle'))
  expect(screen.getByRole('button', { name: 'Loading...' }).hasAttribute('disabled')).toBe(true)
  await act(async () => resolve({} as Source))
  expect(api.sources.create).toHaveBeenCalledOnce()
  expect(screen.getByRole('checkbox', { name: /country-list/ }).hasAttribute('disabled')).toBe(true)
})

it('allows a confirmed source to be added again after it is deleted', async () => {
  vi.mocked(api.sources.create).mockResolvedValue({} as Source)
  const view = (sources: Source[]) => <I18nProvider><SourceCatalog sources={sources} onAdded={() => {}} /></I18nProvider>
  const { container, rerender } = render(view([]))
  const details = container.querySelector('details')!
  details.open = true; fireEvent(details, new Event('toggle'))
  fireEvent.click(await screen.findByRole('checkbox', { name: /country-list/ }))
  fireEvent.click(screen.getByRole('button', { name: 'Add selected (1)' }))
  await waitFor(() => expect(api.sources.create).toHaveBeenCalledOnce())
  expect(screen.getByRole('checkbox', { name: /country-list/ }).hasAttribute('disabled')).toBe(true)
  rerender(view([{ url: catalog[1].url } as Source]))
  rerender(view([]))
  expect(screen.getByRole('checkbox', { name: /country-list/ }).hasAttribute('disabled')).toBe(false)
})
