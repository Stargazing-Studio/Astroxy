import { selectChoice } from '@/lib/test-controls'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { BusinessControls } from './business-controls'
import { I18nProvider } from '@/lib/i18n'
import { api } from '@/lib/api'
import { Settings } from '@/lib/types'

vi.mock('@/lib/api', () => ({ api: { config: { get: vi.fn() }, business: { sessions: vi.fn(), receipts: vi.fn(), rotate: vi.fn(), feedback: vi.fn() } } }))
const row = { id: 'opaque', profile: '', nodeId: 'old', exitIp: '1.1.1.1', generation: 2, expiresAt: '2099-01-01T00:00:00Z', session: 'job', country: 'JP', quality: '' }
beforeEach(() => {
  vi.resetAllMocks(); localStorage.setItem('ep_locale', 'en')
  vi.mocked(api.config.get).mockResolvedValue({ entryAPIKeys: [{ id: 'a', name: 'Alice', key: '' }, { id: 'b', name: 'Bob', key: '' }] } as Settings)
  vi.mocked(api.business.sessions).mockResolvedValue({ items: [row] })
  vi.mocked(api.business.receipts).mockResolvedValue({ items: [{ id: 'receipt', nodeId: 'old', target: 'a.com', expiresAt: row.expiresAt }] })
})
afterEach(() => { cleanup(); localStorage.clear() })

it('retries rotation with the same generation and idempotency key', async () => {
  vi.mocked(api.business.rotate).mockRejectedValueOnce(new Error('timeout')).mockResolvedValue({ ...row, generation: 3, exitIp: '8.8.8.8' })
  render(<I18nProvider><BusinessControls settings={{entryAPIKeys:[{id:"a",name:"Alice",key:""},{id:"b",name:"Bob",key:""}]}} /></I18nProvider>)
  await selectChoice(await screen.findByLabelText('Client identity'), 'a' )
  fireEvent.click(await screen.findByRole('button', { name: 'Change exit IP' }))
  fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
  await screen.findByText('timeout')
  fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
  await screen.findByText('Exit changed for new connections.')
  expect(api.business.rotate).toHaveBeenCalledTimes(2)
  expect(vi.mocked(api.business.rotate).mock.calls[0]).toEqual(vi.mocked(api.business.rotate).mock.calls[1])
  expect(vi.mocked(api.business.rotate).mock.calls[0].slice(0, 4)).toEqual(['a', '', 'opaque', 2])
})

it('uses the selected receipt and clears pending feedback when switching clients', async () => {
  vi.mocked(api.business.feedback).mockResolvedValue()
  render(<I18nProvider><BusinessControls settings={{entryAPIKeys:[{id:"a",name:"Alice",key:""},{id:"b",name:"Bob",key:""}]}} /></I18nProvider>)
  await selectChoice(await screen.findByLabelText('Client identity'), 'a' )
  fireEvent.click(await screen.findByRole('button', { name: 'Start cooldown' }))
  await selectChoice(screen.getByLabelText('Client identity'), 'b' )
  expect(screen.queryByRole('button', { name: 'Confirm' })).toBeNull()
  await waitFor(() => expect(api.business.receipts).toHaveBeenCalledWith('b', '', expect.any(AbortSignal)))
  fireEvent.click(await screen.findByRole('button', { name: 'Start cooldown' }))
  fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
  await waitFor(() => expect(api.business.feedback).toHaveBeenCalledWith('b', '', { receipt: 'receipt', nodeId: 'old', target: 'a.com', cooldownSeconds: 300 }))
})
