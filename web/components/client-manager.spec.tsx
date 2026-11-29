import { selectChoice } from '@/lib/test-controls'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { I18nProvider } from '@/lib/i18n'
import { api } from '@/lib/api'
import { ClientManager } from './client-manager'
import { EntrySubscription } from './entry-subscription'

vi.mock('@/lib/api', () => ({ api: { clients: { list: vi.fn(), create: vi.fn(), update: vi.fn(), rotate: vi.fn(), usage: vi.fn() }, selections: { list: vi.fn() } } }))
beforeEach(() => { vi.resetAllMocks(); localStorage.setItem('ep_locale', 'en'); vi.mocked(api.clients.list).mockResolvedValue({ items: [] }); vi.mocked(api.selections.list).mockResolvedValue({ items: [], references: {} }) })
afterEach(() => { cleanup(); localStorage.clear() })

it('preserves a failed client draft and reveals a generated key once', async () => {
  vi.mocked(api.clients.create).mockRejectedValueOnce(new Error('write failed')).mockResolvedValue({ client: { id: 'client', name: 'Crawler', fingerprint: 'abcdef', legacy: false, policy: null }, key: 'new-client-secret' })
  render(<I18nProvider><ClientManager /></I18nProvider>)
  await screen.findByText('No clients configured.')
  fireEvent.click(screen.getByRole('button', { name: 'Add client' }))
  fireEvent.change(screen.getByLabelText('Client name'), { target: { value: 'Crawler' } })
  fireEvent.change(screen.getByLabelText('Maximum connections (0: unlimited)'), { target: { value: '3' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  await screen.findByText('write failed')
  expect((screen.getByLabelText('Client name') as HTMLInputElement).value).toBe('Crawler')
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  expect((await screen.findByLabelText('New client key') as HTMLInputElement).value).toBe('new-client-secret')
  expect(api.clients.create).toHaveBeenLastCalledWith(expect.objectContaining({ name: 'Crawler', policy: expect.objectContaining({ maxConnections: 3 }) }))
  fireEvent.click(screen.getByRole('button', { name: 'I have saved the key' }))
  expect(screen.queryByLabelText('New client key')).toBeNull()
})

it('encodes the entry credential and clears the generated subscription when edited', async () => {
  render(<I18nProvider><EntrySubscription /></I18nProvider>)
  fireEvent.click(screen.getByText('Subscription through the managed entry'))
  fireEvent.change(screen.getByLabelText('Client key'), { target: { value: 'secret&=x' } })
  fireEvent.click(screen.getByRole('button', { name: 'Generate entry subscription' }))
  const input = await screen.findByLabelText('Entry subscription URL') as HTMLInputElement
  const url = new URL(input.value)
  expect(url.searchParams.get('key')).toBe('secret&=x')
  expect(url.searchParams.get('entry')).toBe('socks5://127.0.0.1:1080')
  fireEvent.change(screen.getByLabelText('Client key'), { target: { value: 'changed' } })
  await waitFor(() => expect(screen.queryByLabelText('Entry subscription URL')).toBeNull())
})

it('scopes customer operations to the selected listener and clears its secret on switching', async()=>{
 const profiles=[{id:'tokyo-id',name:'Tokyo'}] as import('@/lib/types').ListenerProfile[]
 vi.mocked(api.clients.create).mockResolvedValue({client:{id:'regional-client',name:'Regional',fingerprint:'abc',legacy:false,policy:null},key:'regional-secret'})
 render(<I18nProvider><ClientManager profiles={profiles}/></I18nProvider>)
 await selectChoice(screen.getByLabelText('Listener'), 'tokyo-id')
 await waitFor(()=>expect(api.clients.list).toHaveBeenLastCalledWith(expect.any(AbortSignal),'tokyo-id'))
 fireEvent.click(screen.getByRole('button',{name:'Add client'}))
 fireEvent.change(screen.getByLabelText('Client name'),{target:{value:'Regional'}})
 fireEvent.click(screen.getByRole('button',{name:'Save'}))
 await screen.findByDisplayValue('regional-secret')
 expect(api.clients.create).toHaveBeenCalledWith(expect.objectContaining({name:'Regional'}),'tokyo-id')
 await selectChoice(screen.getByLabelText('Listener'), '')
 expect(screen.queryByDisplayValue('regional-secret')).toBeNull()
 await screen.findByText('No clients configured.')
})
