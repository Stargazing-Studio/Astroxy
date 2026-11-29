import { selectChoice } from '@/lib/test-controls'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { SubscriptionGrants } from './subscription-grants'
import { I18nProvider } from '@/lib/i18n'
import { api } from '@/lib/api'
import { SubscriptionGrant } from '@/lib/types'

vi.mock('@/lib/api', () => ({ api: { grants: { list: vi.fn(), create: vi.fn(), rotate: vi.fn(), revoke: vi.fn(), audit: vi.fn() }, clients: { list: vi.fn() },config:{get:vi.fn()}, selections: { list: vi.fn() } } }))
beforeEach(() => { vi.resetAllMocks(); localStorage.setItem('ep_locale', 'en'); vi.mocked(api.grants.list).mockResolvedValue({ items: [] }); vi.mocked(api.clients.list).mockResolvedValue({ items: [] });vi.mocked(api.config.get).mockResolvedValue({listenerProfiles:[]} as never); vi.mocked(api.selections.list).mockResolvedValue({ items: [], references: {} }) })
afterEach(() => { cleanup(); localStorage.clear() })

it('creates a scoped subscription and only displays its returned link', async () => {
  vi.mocked(api.selections.list).mockResolvedValue({ items: [{ id: 'g', name: 'JP', kind: 'group', owner: 'admin', version: 1, spec: { version: 1 } }], references: {} })
  vi.mocked(api.grants.create).mockResolvedValue({ grant: {} as SubscriptionGrant, path: '/api/sub/g/one?token=test-token' })
  render(<I18nProvider><SubscriptionGrants /></I18nProvider>)
  fireEvent.click(screen.getByRole('button', { name: 'New subscription grant' }))
  fireEvent.change(screen.getByLabelText('Subscription name'), { target: { value: 'Team Japan' } })

  await selectChoice(screen.getByLabelText('Business smart group'), 'g' )
  fireEvent.click(screen.getByRole('button', { name: 'Generate subscription link' }))
  expect((await screen.findByLabelText('Independent subscription link') as HTMLInputElement).value).toContain('/api/sub/g/one?token=test-token')
  expect(api.grants.create).toHaveBeenCalledWith(expect.objectContaining({ name: 'Team Japan', groupId: 'g', spec: { version: 1 } }))
  fireEvent.click(screen.getByRole('button', { name: 'Close' }))
  expect(screen.queryByLabelText('Independent subscription link')).toBeNull()
})

it('confirms rotation and preserves the old record after a conflict', async () => {
  const grant = { id: 'one', name: 'Team', version: 3, format: 'clash', limit: 20, disabled: false } as SubscriptionGrant
  vi.mocked(api.grants.list).mockResolvedValue({ items: [grant] })
  vi.mocked(api.grants.rotate).mockRejectedValue(new Error('reload and retry'))
  render(<I18nProvider><SubscriptionGrants /></I18nProvider>)
  fireEvent.click(await screen.findByRole('button', { name: 'Rotate token' }))
  expect(api.grants.rotate).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
  await waitFor(() => expect(api.grants.rotate).toHaveBeenCalledWith('one', 3, 0))
  expect((await screen.findByRole('alert')).textContent).toContain('reload and retry')
  expect(screen.getByRole('button', { name: 'Confirm' })).toBeTruthy()
})

it('loads clients from the selected listener and binds the grant to that stable client ID',async()=>{
 vi.mocked(api.config.get).mockResolvedValue({listenerProfiles:[{id:'tokyo',name:'Tokyo'}]} as never)
 vi.mocked(api.clients.list).mockImplementation(async(_signal,profile)=>({items:profile==='tokyo'?[{id:'regional-client',name:'Regional',fingerprint:'abc',legacy:false,policy:null}]:[]}))
 vi.mocked(api.grants.create).mockResolvedValue({grant:{} as SubscriptionGrant,path:'/api/sub/g/region?token=test'})
 render(<I18nProvider><SubscriptionGrants/></I18nProvider>)
 fireEvent.click(screen.getByRole('button',{name:'New subscription grant'}))

 await selectChoice(screen.getByLabelText('Listener'), 'tokyo')

 await selectChoice(screen.getByLabelText('Associated entry client (optional)'), 'regional-client')
 fireEvent.change(screen.getByLabelText('Subscription name'),{target:{value:'Regional grant'}})
 fireEvent.click(screen.getByRole('button',{name:'Generate subscription link'}))
 await waitFor(()=>expect(api.grants.create).toHaveBeenCalledWith(expect.objectContaining({clientId:'regional-client'})))
})
